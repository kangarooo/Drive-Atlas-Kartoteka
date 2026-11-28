//! Exporting photos for sharing (resized, cropped, watermarked, location
//! removed) and publishing them: a WordPress gallery post per folder, or any
//! cloud storage through rclone.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::path::{Path, PathBuf};
use std::time::Duration;

use anyhow::{anyhow, bail, Result};
use serde::Serialize;

use crate::catalog::{Entry, Store};
use crate::http::{self, Body};
use crate::media::{self, Kind};
use crate::query;

#[derive(Clone, Debug, Serialize)]
pub struct Preset {
    pub name: &'static str,
    /// Long side in pixels (0 = original).
    pub long: u32,
    #[serde(rename = "aspectW")]
    pub aspect_w: u32,
    #[serde(rename = "aspectH")]
    pub aspect_h: u32,
    pub quality: u8,
    pub note: &'static str,
}

pub const PRESETS: &[Preset] = &[
    Preset { name: "web", long: 2048, aspect_w: 0, aspect_h: 0, quality: 85, note: "websites and sharing: 2048 px long side" },
    Preset {
        name: "wordpress",
        long: 2560,
        aspect_w: 0,
        aspect_h: 0,
        quality: 82,
        note: "WordPress: 2560 px, the size WordPress keeps as the original",
    },
    Preset {
        name: "instagram",
        long: 1350,
        aspect_w: 4,
        aspect_h: 5,
        quality: 90,
        note: "Instagram portrait 1080×1350 (4:5, centre crop)",
    },
    Preset { name: "square", long: 1080, aspect_w: 1, aspect_h: 1, quality: 90, note: "square 1080×1080 (centre crop)" },
    Preset { name: "email", long: 1280, aspect_w: 0, aspect_h: 0, quality: 80, note: "small enough to e-mail: 1280 px" },
    Preset { name: "full", long: 0, aspect_w: 0, aspect_h: 0, quality: 92, note: "original size, re-saved as JPEG" },
];

pub fn find_preset(name: &str) -> Option<Preset> {
    PRESETS.iter().find(|p| p.name.eq_ignore_ascii_case(name)).cloned()
}

#[derive(Clone, Debug, Default)]
pub struct Watermark {
    /// PNG with transparency.
    pub file: PathBuf,
    /// br (default), bl, tr, tl, center.
    pub position: String,
    /// Width as % of the picture width (default 20).
    pub size: u32,
    /// 1–100 (default 70).
    pub opacity: u32,
}

pub struct Options<'a> {
    pub preset: Preset,
    /// "jpg" (default) or "png".
    pub format: String,
    pub watermark: Option<Watermark>,
    /// Keep the location in the copies (default: removed).
    pub keep_gps: bool,
    /// No metadata at all in the copies.
    pub strip_all: bool,
    pub recursive: bool,
    /// Search words selecting the photos.
    pub filter: String,
    pub progress: Option<&'a crate::understand::ProgressFn>,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct Item {
    /// Catalog path on the drive.
    pub source: String,
    /// File written.
    pub output: PathBuf,
    /// Sub-folder inside the target (for galleries).
    pub folder: String,
    pub width: u32,
    pub height: u32,
    pub bytes: u64,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub error: String,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct ExportResult {
    pub target: PathBuf,
    pub items: Vec<Item>,
    pub done: usize,
    pub failed: usize,
}

fn stem(p: &str) -> &str {
    let start = p.rfind('/').map(|i| i + 1).unwrap_or(0);
    p[start..].rfind('.').map(|i| &p[..start + i]).unwrap_or(p)
}

/// Copies of the photos in a folder (on a connected drive) into an empty target folder.
pub fn export(store: &Store, drive_id: &str, root: &Path, folder: &str, target: &Path, opt: &Options) -> Result<ExportResult> {
    let format = if opt.format.is_empty() { "jpg" } else { opt.format.as_str() };
    if format != "jpg" && format != "png" {
        bail!("format must be jpg or png");
    }
    let target = std::path::absolute(target)?;
    let folder = folder.trim_matches('/');
    let src = if folder.is_empty() { root.to_path_buf() } else { root.join(folder) };
    if std::fs::read_dir(&target).is_ok_and(|mut d| d.next().is_some()) {
        bail!("{} is not empty; choose a new folder for the copies", target.display());
    }
    if src.starts_with(&target) {
        bail!("the target folder can't contain the photos being exported");
    }
    let logo = match &opt.watermark {
        Some(w) if !w.file.as_os_str().is_empty() => {
            let img = image::open(&w.file).map_err(|e| anyhow!("watermark must be a PNG file: {e}"))?;
            Some(img.to_rgba8())
        }
        _ => None,
    };
    let files = photos(store, drive_id, folder, opt)?;
    if files.is_empty() {
        bail!("no photos to export there");
    }
    std::fs::create_dir_all(&target)?;
    let mut used = HashSet::new();
    let mut items = Vec::new();
    for e in &files {
        let rel = if folder.is_empty() { e.path.as_str() } else { e.path.strip_prefix(&format!("{folder}/")).unwrap_or(&e.path) };
        let mut out = format!("{}.{format}", stem(rel));
        let mut n = 2;
        while used.contains(&out.to_lowercase()) {
            out = format!("{}-{n}.{format}", stem(rel)); // IMG_1.CR2 and IMG_1.JPG both exported
            n += 1;
        }
        used.insert(out.to_lowercase());
        let dir = rel.rfind('/').map(|i| &rel[..i]).unwrap_or("");
        items.push(Item { source: e.path.clone(), output: target.join(&out), folder: dir.into(), ..Default::default() });
    }
    let total = items.len();
    let next = std::sync::atomic::AtomicUsize::new(0);
    let done = std::sync::atomic::AtomicUsize::new(0);
    let results: std::sync::Mutex<Vec<Option<Result<Size>>>> = std::sync::Mutex::new((0..total).map(|_| None).collect());
    std::thread::scope(|s| {
        for _ in 0..4 {
            s.spawn(|| loop {
                let i = next.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                let Some(it) = items.get(i) else { break };
                let r = export_one(&root.join(&it.source), &it.output, format, opt, logo.as_ref());
                results.lock().unwrap()[i] = Some(r);
                let d = done.fetch_add(1, std::sync::atomic::Ordering::Relaxed) + 1;
                if let Some(p) = opt.progress {
                    p(d, total, &it.source);
                }
            });
        }
    });
    let mut res = ExportResult { target, ..Default::default() };
    for (mut it, r) in items.into_iter().zip(results.into_inner().unwrap()) {
        match r.unwrap() {
            Ok((w, h, b)) => {
                (it.width, it.height, it.bytes) = (w, h, b);
                res.done += 1;
            }
            Err(e) => {
                it.error = e.to_string();
                res.failed += 1;
            }
        }
        res.items.push(it);
    }
    Ok(res)
}

fn photos(store: &Store, drive_id: &str, folder: &str, opt: &Options) -> Result<Vec<Entry>> {
    let q = if opt.filter.trim().is_empty() { None } else { Some(query::parse(&opt.filter)?) };
    let mut jpegs = HashSet::new();
    let mut out = Vec::new();
    for e in store.entries(drive_id)?.iter() {
        let ext = e.ext();
        if e.is_dir || !media::is_photo(&ext) || !media::decodable(&ext) {
            continue;
        }
        let dir = e.dir();
        let inside =
            if opt.recursive { folder.is_empty() || dir == folder || dir.starts_with(&format!("{folder}/")) } else { dir == folder };
        if !inside || q.as_ref().is_some_and(|q| !q.is_empty() && !q.match_entry(e)) {
            continue;
        }
        if ext == "jpg" || ext == "jpeg" {
            jpegs.insert(stem(&e.path).to_lowercase());
        }
        out.push(e.clone());
    }
    // A RAW with its camera JPEG: the JPEG is the photo to share.
    out.retain(|e| !(media::kind_of(&e.ext()) == Kind::Raw && jpegs.contains(&stem(&e.path).to_lowercase())));
    out.sort_by(|a, b| a.path.cmp(&b.path));
    Ok(out)
}

/// Width, height and bytes of a copy.
type Size = (u32, u32, u64);

fn export_one(src: &Path, out_path: &Path, format: &str, opt: &Options, logo: Option<&image::RgbaImage>) -> Result<Size> {
    if std::fs::symlink_metadata(out_path).is_ok() {
        bail!("already exists");
    }
    let ext = src.extension().map(|e| e.to_string_lossy().to_lowercase()).unwrap_or_default();
    let (mut img, _) = media::full(src, &ext, 0)?;
    let p = &opt.preset;
    if p.aspect_w > 0 && p.aspect_h > 0 {
        img = crop_aspect(&img, p.aspect_w, p.aspect_h);
    }
    if p.long > 0 && (img.width() > p.long || img.height() > p.long) {
        img = media::resize(&img, p.long);
    }
    if let (Some(logo), Some(w)) = (logo, &opt.watermark) {
        stamp(&mut img, logo, w);
    }
    let data = if format == "png" {
        let mut c = std::io::Cursor::new(Vec::new());
        img.write_to(&mut c, image::ImageFormat::Png)?;
        c.into_inner()
    } else {
        let exif = if opt.strip_all { None } else { media::export_exif(src, opt.keep_gps).filter(|x| x.len() + 2 <= 0xFFFF) };
        media::write_jpeg_with_exif(&img, if p.quality == 0 { 85 } else { p.quality }, exif.as_deref())?
    };
    if let Some(d) = out_path.parent() {
        std::fs::create_dir_all(d)?;
    }
    let write = || -> std::io::Result<()> {
        use std::io::Write;
        let mut f = std::fs::OpenOptions::new().write(true).create_new(true).open(out_path)?;
        f.write_all(&data)
    };
    if let Err(e) = write() {
        let _ = std::fs::remove_file(out_path);
        return Err(e.into());
    }
    Ok((img.width(), img.height(), data.len() as u64))
}

fn crop_aspect(img: &image::RgbaImage, aw: u32, ah: u32) -> image::RgbaImage {
    let (w, h) = img.dimensions();
    let (x, y, cw, ch) = if (w as u64) * (ah as u64) > (h as u64) * (aw as u64) {
        let nw = h * aw / ah; // too wide
        ((w - nw) / 2, 0, nw, h)
    } else {
        let nh = w * ah / aw;
        (0, (h - nh) / 2, w, nh)
    };
    image::imageops::crop_imm(img, x, y, cw, ch).to_image()
}

fn stamp(img: &mut image::RgbaImage, logo: &image::RgbaImage, wm: &Watermark) {
    let size = if (1..=100).contains(&wm.size) { wm.size } else { 20 };
    let op = if (1..=100).contains(&wm.opacity) { wm.opacity } else { 70 };
    let (w, h) = img.dimensions();
    let lw = w * size / 100;
    if lw < 1 || logo.width() == 0 {
        return;
    }
    let lh = (logo.height() * lw / logo.width()).max(1);
    let scaled = media::resize_to(logo, lw, lh);
    let margin = w / 50;
    let (x, y) = match wm.position.as_str() {
        "tl" => (margin as i64, margin as i64),
        "tr" => (w as i64 - lw as i64 - margin as i64, margin as i64),
        "bl" => (margin as i64, h as i64 - lh as i64 - margin as i64),
        "center" | "c" => ((w as i64 - lw as i64) / 2, (h as i64 - lh as i64) / 2),
        _ => (w as i64 - lw as i64 - margin as i64, h as i64 - lh as i64 - margin as i64),
    };
    let ma = (op * 255 / 100) as f32 / 255.0;
    for (sx, sy, p) in scaled.enumerate_pixels() {
        let (dx, dy) = (x + sx as i64, y + sy as i64);
        if dx < 0 || dy < 0 || dx >= w as i64 || dy >= h as i64 {
            continue;
        }
        let a = p[3] as f32 / 255.0 * ma;
        let d = img.get_pixel_mut(dx as u32, dy as u32);
        for c in 0..3 {
            d[c] = (p[c] as f32 * a + d[c] as f32 * (1.0 - a)).round() as u8;
        }
    }
}

/// The pictures already in a folder, to publish them as they are.
pub fn from_dir(dir: &Path) -> Result<ExportResult> {
    let dir = std::path::absolute(dir)?;
    let mut res = ExportResult { target: dir.clone(), ..Default::default() };
    fn walk(base: &Path, d: &Path, res: &mut ExportResult) -> Result<()> {
        let mut ents: Vec<_> = std::fs::read_dir(d)?.flatten().collect();
        ents.sort_by_key(|e| e.file_name());
        for e in ents {
            let p = e.path();
            let name = e.file_name().to_string_lossy().into_owned();
            if p.is_dir() {
                if !name.starts_with('.') {
                    walk(base, &p, res)?;
                }
                continue;
            }
            let ext = p.extension().map(|e| e.to_string_lossy().to_lowercase()).unwrap_or_default();
            if !matches!(ext.as_str(), "jpg" | "jpeg" | "png" | "gif" | "webp") {
                continue;
            }
            let rel = d.strip_prefix(base).unwrap_or(Path::new("")).to_string_lossy().replace('\\', "/");
            res.items.push(Item { output: p, folder: rel, ..Default::default() });
            res.done += 1;
        }
        Ok(())
    }
    walk(&dir, &dir, &mut res)?;
    if res.items.is_empty() {
        bail!("no pictures in {}", dir.display());
    }
    Ok(res)
}

// ---------- WordPress ----------

pub struct WordPress {
    /// https://example.com
    pub site: String,
    pub user: String,
    /// An application password, not the login password.
    pub password: String,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct Gallery {
    pub folder: String,
    pub title: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub category: String,
    #[serde(rename = "postId", skip_serializing_if = "is_zero")]
    pub post_id: i64,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub link: String,
    pub media: usize,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub error: String,
}

fn is_zero(n: &i64) -> bool {
    *n == 0
}

#[derive(Default)]
pub struct UploadOptions<'a> {
    /// draft (default), publish, private or pending.
    pub status: String,
    /// Post title for a single folder (default: the folder name).
    pub title: String,
    /// Category for every post (default: the parent folder name).
    pub category: String,
    pub progress: Option<&'a crate::understand::ProgressFn>,
}

struct MediaItem {
    id: i64,
    source_url: String,
}

fn query_escape(s: &str) -> String {
    s.bytes()
        .map(|b| match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => (b as char).to_string(),
            b' ' => "+".into(),
            _ => format!("%{b:02X}"),
        })
        .collect()
}

impl WordPress {
    fn call(&self, method: &str, p: &str, body: Body, content_type: &str, extra: &[(&str, &str)]) -> Result<serde_json::Value> {
        let url = format!("{}/wp-json/wp/v2/{p}", self.site.trim_end_matches('/'));
        let mut headers: Vec<(&str, &str)> = extra.to_vec();
        if !content_type.is_empty() {
            headers.push(("Content-Type", content_type));
        }
        let pw = self.password.replace(' ', "");
        let r = http::curl(method, &url, Some((&self.user, &pw)), &headers, body, Duration::from_secs(300))?;
        let v: serde_json::Value = serde_json::from_slice(&r.body).unwrap_or(serde_json::Value::Null);
        if r.status >= 300 {
            let mut msg = v["message"].as_str().map(crate::xmp::unescape).unwrap_or_else(|| format!("HTTP {}", r.status));
            if r.status == 401 || r.status == 403 {
                msg += " (check the user name and the application password)";
            }
            bail!("WordPress: {msg}");
        }
        Ok(v)
    }

    /// Checks the address and login; returns the user's name.
    pub fn check(&self) -> Result<String> {
        let s = &self.site;
        if !s.starts_with("https://") && !s.starts_with("http://localhost") && !s.starts_with("http://127.0.0.1") {
            bail!("use an https:// address, so the password isn't sent in the clear");
        }
        Ok(self.call("GET", "users/me?context=edit", Body::None, "", &[])?["name"].as_str().unwrap_or("").to_string())
    }

    fn category(&self, name: &str) -> Result<i64> {
        let found = self.call("GET", &format!("categories?per_page=100&search={}", query_escape(name)), Body::None, "", &[])?;
        for c in found.as_array().into_iter().flatten() {
            if crate::xmp::unescape(c["name"].as_str().unwrap_or("")).eq_ignore_ascii_case(name) {
                return Ok(c["id"].as_i64().unwrap_or(0));
            }
        }
        let body = serde_json::to_vec(&serde_json::json!({"name": name}))?;
        Ok(self.call("POST", "categories", Body::Bytes(&body), "application/json", &[])?["id"].as_i64().unwrap_or(0))
    }

    fn upload(&self, file: &Path) -> Result<MediaItem> {
        let ct = match file.extension().map(|e| e.to_string_lossy().to_lowercase()).as_deref() {
            Some("jpg" | "jpeg") => "image/jpeg",
            Some("png") => "image/png",
            Some("gif") => "image/gif",
            Some("webp") => "image/webp",
            _ => "application/octet-stream",
        };
        let name = file.file_name().map(|n| n.to_string_lossy().replace('"', "")).unwrap_or_default();
        let disp = format!("attachment; filename=\"{name}\"");
        let v = self.call("POST", "media", Body::File(file), ct, &[("Content-Disposition", &disp)])?;
        Ok(MediaItem { id: v["id"].as_i64().unwrap_or(0), source_url: v["source_url"].as_str().unwrap_or("").into() })
    }

    /// One gallery post per folder of the export.
    pub fn publish(&self, res: &ExportResult, opt: &UploadOptions) -> Result<Vec<Gallery>> {
        let status = if opt.status.is_empty() { "draft" } else { opt.status.as_str() };
        if !matches!(status, "draft" | "publish" | "private" | "pending") {
            bail!("status must be draft, publish, private or pending");
        }
        let mut by_folder: BTreeMap<&str, Vec<&Item>> = BTreeMap::new();
        for it in res.items.iter().filter(|i| i.error.is_empty()) {
            by_folder.entry(&it.folder).or_default().push(it);
        }
        let total: usize = by_folder.values().map(|v| v.len()).sum();
        let n_folders = by_folder.len();
        let mut done = 0;
        let mut cats: HashMap<String, i64> = HashMap::new();
        let mut out = Vec::new();
        for (folder, items) in by_folder {
            let mut g = Gallery { folder: folder.into(), title: folder.rsplit('/').next().unwrap_or(folder).into(), ..Default::default() };
            if folder.is_empty() {
                g.title = res.target.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
            }
            if !opt.title.is_empty() && n_folders == 1 {
                g.title = opt.title.clone();
            }
            g.category = opt.category.clone();
            if g.category.is_empty() && folder.contains('/') {
                let parent = &folder[..folder.rfind('/').unwrap()];
                g.category = parent.rsplit('/').next().unwrap_or(parent).into();
            }
            let mut ids = Vec::new();
            for it in items {
                let r = self.upload(&it.output);
                done += 1;
                if let Some(p) = opt.progress {
                    p(done, total, &it.output.to_string_lossy());
                }
                match r {
                    Ok(m) => ids.push(m),
                    Err(e) => {
                        g.error = e.to_string();
                        break;
                    }
                }
            }
            g.media = ids.len();
            if g.error.is_empty() && !ids.is_empty() {
                let mut post = serde_json::json!({"title": g.title, "status": status, "content": gallery_block(&ids)});
                if !g.category.is_empty() {
                    let key = g.category.to_lowercase();
                    let id = match cats.get(&key) {
                        Some(id) => Ok(*id),
                        None => self.category(&g.category),
                    };
                    match id {
                        Ok(id) => {
                            cats.insert(key, id);
                            post["categories"] = serde_json::json!([id]);
                        }
                        Err(e) => g.error = e.to_string(),
                    }
                }
                post["featured_media"] = ids[ids.len() / 2].id.into(); // a picture from the middle, like the folder covers
                if g.error.is_empty() {
                    let body = serde_json::to_vec(&post)?;
                    match self.call("POST", "posts", Body::Bytes(&body), "application/json", &[]) {
                        Ok(v) => {
                            g.post_id = v["id"].as_i64().unwrap_or(0);
                            g.link = v["link"].as_str().unwrap_or("").into();
                        }
                        Err(e) => g.error = e.to_string(),
                    }
                }
            }
            let stop = g.error.contains("password"); // a login problem won't fix itself for the next folder
            out.push(g);
            if stop {
                break;
            }
        }
        Ok(out)
    }
}

fn gallery_block(ms: &[MediaItem]) -> String {
    let mut b = String::from(
        "<!-- wp:gallery {\"linkTo\":\"none\"} -->\n<figure class=\"wp-block-gallery has-nested-images columns-default is-cropped\">",
    );
    for m in ms {
        b += &format!(
            "\n<!-- wp:image {{\"id\":{},\"sizeSlug\":\"large\",\"linkDestination\":\"none\"}} -->\n<figure class=\"wp-block-image size-large\"><img src=\"{}\" alt=\"\" class=\"wp-image-{}\"/></figure>\n<!-- /wp:image -->",
            m.id,
            crate::xmp::escape(&m.source_url),
            m.id
        );
    }
    b + "\n</figure>\n<!-- /wp:gallery -->"
}

// ---------- rclone ----------

pub fn rclone_path() -> Option<PathBuf> {
    let paths = std::env::var_os("PATH")?;
    std::env::split_paths(&paths).map(|d| d.join(if cfg!(windows) { "rclone.exe" } else { "rclone" })).find(|p| p.is_file())
}

/// Copies a folder to cloud storage ("remote:path") with rclone, showing its progress.
pub fn rclone(dir: &Path, remote: &str) -> Result<()> {
    let Some(bin) = rclone_path() else {
        bail!("rclone is not installed: get it from https://rclone.org/downloads/ and run `rclone config` once to add your storage");
    };
    if !remote.contains(':') {
        bail!("the remote needs a name and a path, like \"b2:photos/2024\" (see rclone listremotes)");
    }
    let st = crate::hidecmd::command(&bin.to_string_lossy()).args(["copy", "--progress"]).arg(dir).arg(remote).status()?;
    if !st.success() {
        bail!("rclone: {st}");
    }
    Ok(())
}

/// Like rclone(), but collects its output (for the window app): Ok(output) or Err((error, output)).
pub fn rclone_quiet(src: &Path, remote: &str) -> std::result::Result<String, (String, String)> {
    let Some(bin) = rclone_path() else {
        return Err((
            "rclone is not installed: get it from https://rclone.org/downloads/ and run `rclone config` once to add your storage".into(),
            String::new(),
        ));
    };
    if !remote.contains(':') {
        return Err(("the remote needs a name and a path, like \"b2:photos/2024\" (see rclone listremotes)".into(), String::new()));
    }
    let out = crate::hidecmd::command(&bin.to_string_lossy()).args(["copy", "--progress"]).arg(src).arg(remote).output();
    match out {
        Err(e) => Err((e.to_string(), String::new())),
        Ok(o) => {
            let text = format!("{}{}", String::from_utf8_lossy(&o.stdout), String::from_utf8_lossy(&o.stderr));
            if o.status.success() {
                Ok(text)
            } else {
                Err((format!("rclone: {}", o.status), text))
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn export_presets_and_pairs() {
        let cat = tempfile::tempdir().unwrap();
        let disk = tempfile::tempdir().unwrap();
        let out = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        std::fs::create_dir_all(disk.path().join("S")).unwrap();
        let img = image::RgbaImage::from_fn(400, 300, |x, y| image::Rgba([(x % 256) as u8, (y % 256) as u8, 90, 255]));
        image::DynamicImage::ImageRgba8(img).to_rgb8().save(disk.path().join("S/IMG_1.JPG")).unwrap();
        std::fs::write(disk.path().join("S/IMG_1.CR3"), b"raw").unwrap();
        let e = |p: &str| Entry { path: p.into(), size: 1, ..Default::default() };
        st.save_entries("a", vec![e("S/IMG_1.JPG"), e("S/IMG_1.CR3")]).unwrap();
        let opt = Options {
            preset: find_preset("square").unwrap(),
            format: String::new(),
            watermark: None,
            keep_gps: false,
            strip_all: false,
            recursive: false,
            filter: String::new(),
            progress: None,
        };
        let target = out.path().join("web");
        let r = export(&st, "a", disk.path(), "S", &target, &opt).unwrap();
        assert_eq!((r.done, r.failed, r.items.len()), (1, 0, 1), "{:?}", r.items);
        assert_eq!((r.items[0].width, r.items[0].height), (300, 300));
        assert!(export(&st, "a", disk.path(), "S", &target, &opt).is_err(), "the target isn't empty any more");
        assert_eq!(from_dir(&target).unwrap().items.len(), 1);
        assert!(gallery_block(&[MediaItem { id: 7, source_url: "https://x/a.jpg".into() }]).contains("wp-image-7"));
    }
}
