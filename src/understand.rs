//! Words for photos: colour and light words made here, and – with Ollama
//! running on this computer – what is in the picture, from a local vision
//! model (nothing is sent anywhere else). Plus a "desktop index": one small
//! web page per folder, so the computer's own search finds files on drives
//! that are unplugged.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::path::{Path, PathBuf};
use std::sync::{LazyLock, Mutex};
use std::time::Duration;

use anyhow::{anyhow, bail, Result};
use base64::Engine;
use regex::Regex;
use serde::Serialize;

use crate::catalog::{Drive, Entry, Store};
use crate::{http, media};

/// Latvian words people search for → the English picture words.
static LATVIAN: LazyLock<HashMap<&'static str, &'static str>> = LazyLock::new(|| {
    [
        ("suns", "dog"),
        ("suņi", "dog"),
        ("suņa", "dog"),
        ("kucēns", "dog"),
        ("kaķis", "cat"),
        ("kaķi", "cat"),
        ("kaķēns", "cat"),
        ("putns", "bird"),
        ("putni", "bird"),
        ("zirgs", "horse"),
        ("zirgi", "horse"),
        ("govs", "cow"),
        ("aita", "sheep"),
        ("zivs", "fish"),
        ("cilvēks", "person"),
        ("cilvēki", "people"),
        ("bērns", "child"),
        ("bērni", "children"),
        ("mazulis", "baby"),
        ("zīdainis", "baby"),
        ("sieviete", "woman"),
        ("vīrietis", "man"),
        ("ģimene", "family"),
        ("draugi", "friends"),
        ("seja", "face"),
        ("portrets", "portrait"),
        ("līgava", "bride"),
        ("līgavainis", "groom"),
        ("kāzas", "wedding"),
        ("kāzu", "wedding"),
        ("svētki", "celebration"),
        ("ballīte", "party"),
        ("dzimšanas", "birthday"),
        ("dzimšanasdiena", "birthday"),
        ("torte", "cake"),
        ("kūka", "cake"),
        ("ēdiens", "food"),
        ("galds", "table"),
        ("saulriets", "sunset"),
        ("saullēkts", "sunset"),
        ("saule", "sun"),
        ("nakts", "night"),
        ("tumsa", "dark"),
        ("debesis", "sky"),
        ("mākoņi", "clouds"),
        ("lietus", "rain"),
        ("sniegs", "snow"),
        ("ziema", "winter"),
        ("vasara", "summer"),
        ("pavasaris", "spring"),
        ("rudens", "autumn"),
        ("jūra", "sea"),
        ("jūrmala", "beach"),
        ("pludmale", "beach"),
        ("ezers", "lake"),
        ("upe", "river"),
        ("ūdens", "water"),
        ("mežs", "forest"),
        ("koki", "trees"),
        ("koks", "tree"),
        ("zāle", "grass"),
        ("daba", "nature"),
        ("zaļumi", "greenery"),
        ("ziedi", "flowers"),
        ("zieds", "flower"),
        ("puķes", "flowers"),
        ("kalni", "mountains"),
        ("kalns", "mountain"),
        ("lauks", "field"),
        ("dārzs", "garden"),
        ("pilsēta", "city"),
        ("iela", "street"),
        ("māja", "house"),
        ("ēka", "building"),
        ("baznīca", "church"),
        ("pils", "castle"),
        ("tilts", "bridge"),
        ("auto", "car"),
        ("mašīna", "car"),
        ("automašīna", "car"),
        ("velosipēds", "bicycle"),
        ("laiva", "boat"),
        ("kuģis", "ship"),
        ("lidmašīna", "airplane"),
        ("vilciens", "train"),
        ("sports", "sport"),
        ("futbols", "football"),
        ("koncerts", "concert"),
        ("mūzika", "music"),
        ("skatuve", "stage"),
        ("teātris", "theatre"),
        ("melnbalts", "black-and-white"),
        ("melnbaltas", "black-and-white"),
        ("gaišs", "bright"),
        ("telpa", "indoors"),
        ("ārā", "outdoors"),
        ("dokuments", "document"),
        ("teksts", "text"),
        ("ekrānuzņēmums", "screenshot"),
        ("karte", "map"),
        ("grāmata", "book"),
        ("ziemassvētki", "christmas"),
        ("jāņi", "midsummer"),
        ("līgo", "midsummer"),
        ("ugunskurs", "bonfire"),
        ("uguņošana", "fireworks"),
        ("dzīvnieks", "animal"),
        ("dzīvnieki", "animals"),
        ("ainava", "landscape"),
    ]
    .into_iter()
    .collect()
});

/// A search word and, for a Latvian word, its English picture word.
pub fn expand(word: &str) -> Vec<String> {
    let w = word.to_lowercase();
    let mut out = vec![w.clone()];
    if let Some(en) = LATVIAN.get(w.as_str()) {
        out.push(en.to_string());
    }
    out
}

/// The marker among a photo's words that a vision model described it.
pub const MODEL_MARK: &str = "~ai";

const VISION_MODELS: &[&str] = &[
    "moondream",
    "llava",
    "llava-phi3",
    "llava-llama3",
    "bakllava",
    "minicpm-v",
    "qwen2.5vl",
    "qwen2-vl",
    "gemma3",
    "llama3.2-vision",
    "granite3.2-vision",
];

const PROMPT: &str = "List the main things visible in this photo: people, animals, objects, places, events and the kind of scene. Answer with 3 to 10 single English words or short terms, lower case, separated by commas, and nothing else.";

/// A vision model in Ollama on this computer.
#[derive(Clone, Debug, Default)]
pub struct Ollama {
    /// Default http://127.0.0.1:11434 (or $OLLAMA_HOST).
    pub url: String,
    /// Default: the first vision model installed.
    pub model: String,
}

impl Ollama {
    fn base(&self) -> String {
        if !self.url.is_empty() {
            return self.url.trim_end_matches('/').to_string();
        }
        if let Ok(mut u) = std::env::var("OLLAMA_HOST") {
            if !u.is_empty() {
                if !u.starts_with("http") {
                    u = format!("http://{u}");
                }
                return u.trim_end_matches('/').to_string();
            }
        }
        "http://127.0.0.1:11434".into()
    }

    /// Checks Ollama runs and picks the model; returns its name.
    pub fn available(&mut self) -> Result<String> {
        let r = http::request("GET", &format!("{}/api/tags", self.base()), None, Duration::from_secs(2))
            .map_err(|_| anyhow!("Ollama isn't running on this computer (get it from ollama.com, then: ollama pull moondream)"))?;
        let v: serde_json::Value = serde_json::from_slice(&r.body)?;
        let names: Vec<String> =
            v["models"].as_array().into_iter().flatten().filter_map(|m| m["name"].as_str().map(String::from)).collect();
        if !self.model.is_empty() {
            if names.iter().any(|n| *n == self.model || n.trim_end_matches(":latest") == self.model) {
                return Ok(self.model.clone());
            }
            bail!("the model {:?} isn't installed (ollama pull {})", self.model, self.model);
        }
        for want in VISION_MODELS {
            if let Some(n) = names.iter().find(|n| n.starts_with(want)) {
                self.model = n.clone();
                return Ok(n.clone());
            }
        }
        bail!("no vision model in Ollama: run  ollama pull moondream  (small) or  ollama pull llava")
    }

    /// Words for what the picture shows.
    pub fn describe(&self, jpg: &[u8]) -> Result<Vec<String>> {
        let body = serde_json::to_vec(&serde_json::json!({
            "model": self.model, "prompt": PROMPT, "stream": false,
            "images": [base64::engine::general_purpose::STANDARD.encode(jpg)],
            "options": {"temperature": 0},
        }))?;
        let r = http::request("POST", &format!("{}/api/generate", self.base()), Some(&body), Duration::from_secs(180))?;
        let v: serde_json::Value = serde_json::from_slice(&r.body)?;
        if let Some(e) = v["error"].as_str().filter(|e| !e.is_empty()) {
            bail!("{e}");
        }
        Ok(parse_words(v["response"].as_str().unwrap_or("")))
    }
}

static WORD: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"^[a-z][a-z \-]{1,24}$").unwrap());

pub fn parse_words(s: &str) -> Vec<String> {
    let mut s = s.to_lowercase();
    for (a, b) in [("\n", ","), (";", ","), (".", ","), ("*", ""), ("- ", ","), ("•", ",")] {
        s = s.replace(a, b);
    }
    let mut out: Vec<String> = Vec::new();
    for part in s.split(',') {
        let w = part.trim().trim_matches(['"', '\'', ' ']).trim();
        let w = w.strip_prefix("a ").unwrap_or(w);
        let w = w.strip_prefix("the ").unwrap_or(w).replace(' ', "-");
        if WORD.is_match(&w) && !out.contains(&w) && out.len() < 12 {
            out.push(w);
        }
    }
    out
}

/// Called with (done, total, file being read).
pub type ProgressFn = dyn Fn(usize, usize, &str) + Sync;

#[derive(Default)]
pub struct Options<'a> {
    /// Connected drives (files are read there when no preview is saved).
    pub roots: HashMap<String, PathBuf>,
    pub drive_id: String,
    /// None: colour words only.
    pub model: Option<Ollama>,
    /// Describe photos again even if they have model words.
    pub redo: bool,
    /// Stop after this many photos (0 = all).
    pub limit: usize,
    pub progress: Option<&'a ProgressFn>,
}

#[derive(Debug, Default, Serialize)]
pub struct RunResult {
    pub photos: usize,
    pub tagged: usize,
    /// By the vision model.
    pub described: usize,
    /// No preview and drive not connected.
    pub skipped: usize,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub model: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub error: String,
}

pub fn run(store: &Store, mut opt: Options) -> Result<RunResult> {
    let mut res = RunResult::default();
    if let Some(m) = opt.model.as_mut() {
        res.model = m.available()?;
    }
    let mut lists: HashMap<String, Vec<Entry>> = HashMap::new();
    let mut jobs: Vec<(String, usize)> = Vec::new();
    for d in store.drives().into_iter().filter(|d| opt.drive_id.is_empty() || d.id == opt.drive_id) {
        let es = store.entries(&d.id)?.to_vec();
        for (i, e) in es.iter().enumerate().filter(|(_, e)| !e.is_dir && media::is_photo(&e.ext())) {
            res.photos += 1;
            let has = if opt.model.is_some() { format!(" {} ", e.tags).contains(&format!(" {MODEL_MARK} ")) } else { !e.tags.is_empty() };
            if !has || opt.redo {
                jobs.push((d.id.clone(), i));
            }
        }
        lists.insert(d.id.clone(), es);
    }
    if opt.limit > 0 {
        jobs.truncate(opt.limit);
    }
    let workers = if opt.model.is_some() { 1 } else { std::thread::available_parallelism().map(|n| n.get()).unwrap_or(2).min(8) };
    let next = std::sync::atomic::AtomicUsize::new(0);
    let shared = Mutex::new((&mut res, &mut lists, 0usize));
    let (jobs, opt) = (&jobs, &opt);
    std::thread::scope(|s| {
        for _ in 0..workers {
            s.spawn(|| loop {
                let k = next.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                let Some((drive, idx)) = jobs.get(k) else { break };
                let e = shared.lock().unwrap().1[drive][*idx].clone();
                let img = picture(store, drive, &e, opt.roots.get(drive).map(|p| p.as_path()));
                let (mut tags, mut words, mut err) = (None, Vec::new(), None);
                if let Ok(img) = &img {
                    tags = Some(media::colour_tags(img));
                    if let Some(m) = &opt.model {
                        let jpg = media::encode_jpeg(&media::resize(img, 512), 85);
                        match jpg.and_then(|j| m.describe(&j)) {
                            Ok(mut w) => {
                                w.push(MODEL_MARK.into());
                                words = w;
                            }
                            Err(e) => err = Some(e.to_string()),
                        }
                    }
                }
                let mut g = shared.lock().unwrap();
                if img.is_err() {
                    g.0.skipped += 1;
                } else {
                    let mut old: Vec<&str> = e.tags.split_whitespace().collect();
                    if tags.is_some() {
                        old = media::without_colour_tags(old); // fresh colour words replace the old ones
                    }
                    if !words.is_empty() && opt.redo {
                        old.clear(); // described again: the model's new words replace its old ones
                    }
                    let merged = media::merge_tags([old, tags.clone().unwrap_or_default(), words.iter().map(|w| w.as_str()).collect()]);
                    g.1.get_mut(drive).unwrap()[*idx].tags = merged;
                    g.0.tagged += 1;
                    if !words.is_empty() {
                        g.0.described += 1;
                    }
                    if let (Some(e), true) = (err, g.0.error.is_empty()) {
                        g.0.error = e;
                    }
                }
                g.2 += 1;
                if let Some(p) = opt.progress {
                    p(g.2, jobs.len(), &e.path);
                }
            });
        }
    });
    for (id, es) in lists {
        store.save_entries(&id, es)?;
    }
    Ok(res)
}

fn picture(store: &Store, drive: &str, e: &Entry, root: Option<&Path>) -> Result<image::RgbaImage> {
    if e.thumb {
        if let Ok(img) = image::open(store.thumb_path(drive, &e.path)) {
            return Ok(img.to_rgba8());
        }
    }
    match root {
        Some(root) if media::decodable(&e.ext()) => Ok(media::preview(&root.join(&e.path), &e.ext(), 512)?.0),
        _ => bail!("no preview"),
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct WordCount {
    pub word: String,
    pub count: usize,
}

/// Every picture word in the catalog with how often it is used.
pub fn words(store: &Store) -> Vec<WordCount> {
    let mut counts: HashMap<String, usize> = HashMap::new();
    for d in store.drives() {
        for e in store.entries(&d.id).unwrap_or_default().iter() {
            for t in e.tags.split_whitespace().filter(|t| *t != MODEL_MARK) {
                *counts.entry(t.to_string()).or_insert(0) += 1;
            }
        }
    }
    let mut out: Vec<WordCount> = counts.into_iter().map(|(word, count)| WordCount { word, count }).collect();
    out.sort_by(|a, b| b.count.cmp(&a.count).then(a.word.cmp(&b.word)));
    out
}

// ---------- desktop index ----------

pub fn desktop_index_dir() -> Result<PathBuf> {
    let home = dirs::home_dir().ok_or_else(|| anyhow!("no home folder"))?;
    let docs = home.join("Documents");
    Ok(if docs.is_dir() { docs } else { home }.join("Drive Atlas index"))
}

const MARKER: &str = r#"<meta name="generator" content="Drive Atlas desktop index">"#;

#[derive(Debug, Default, Serialize)]
pub struct IndexResult {
    pub dir: PathBuf,
    pub pages: usize,
    pub files: usize,
    pub removed: usize,
}

/// Writes one page per catalogued folder into `dir` (default: Documents/Drive Atlas index).
pub fn write_desktop_index(store: &Store, dir: Option<&Path>) -> Result<IndexResult> {
    let dir = match dir {
        Some(d) => d.to_path_buf(),
        None => desktop_index_dir()?,
    };
    let mut res = IndexResult { dir: dir.clone(), ..Default::default() };
    std::fs::create_dir_all(&dir)?;
    let mut keep = HashSet::new();
    for d in store.drives() {
        let es = store.entries(&d.id)?;
        let mut by_dir: BTreeMap<&str, Vec<&Entry>> = BTreeMap::new();
        for e in es.iter().filter(|e| !e.is_dir) {
            by_dir.entry(e.dir()).or_default().push(e);
        }
        for (folder, files) in by_dir {
            let name = page_name(&d.label, folder);
            keep.insert(name.clone());
            let page = render_page(&d, folder, &files);
            let p = dir.join(&name);
            if let Ok(old) = std::fs::read(&p) {
                if old == page.as_bytes() {
                    res.pages += 1;
                    res.files += files.len();
                    continue;
                }
                if !String::from_utf8_lossy(&old).contains(MARKER) {
                    continue; // not ours: leave it
                }
            }
            std::fs::write(&p, page)?;
            res.pages += 1;
            res.files += files.len();
        }
    }
    for e in std::fs::read_dir(&dir)?.flatten() {
        let n = e.file_name().to_string_lossy().into_owned();
        if e.path().is_dir() || keep.contains(&n) || !n.ends_with(".html") {
            continue;
        }
        if std::fs::read(e.path()).is_ok_and(|b| String::from_utf8_lossy(&b).contains(MARKER)) && std::fs::remove_file(e.path()).is_ok() {
            res.removed += 1;
        }
    }
    let mut readme = String::from(
        "This folder is made by Drive Atlas (drive-atlas index-desktop). Each page lists the files of one folder on one\ndrive, so your computer's search can find files on drives that are unplugged. It is rebuilt each time;\nyou can delete it at any time.\n",
    );
    if cfg!(windows) {
        readme += "\nIf Windows Search doesn't find these pages, add this folder in Settings → Search → Searching Windows.\n";
    }
    let _ = std::fs::write(dir.join("README.txt"), readme);
    if res.pages == 0 {
        bail!("the catalog has no files yet");
    }
    Ok(res)
}

fn page_name(label: &str, folder: &str) -> String {
    let mut name = label.to_string();
    if !folder.is_empty() {
        name += &format!(" – {}", folder.replace('/', " › "));
    }
    let name: String = name.chars().map(|c| if "/\\:*?\"<>|".contains(c) || (c as u32) < 32 { '_' } else { c }).collect();
    let name = if name.chars().count() > 120 {
        let sum = crate::hash::sha1(format!("{label}\0{folder}").as_bytes());
        format!("{}… {}", name.chars().take(100).collect::<String>(), hex::encode(&sum[..4]))
    } else {
        name
    };
    format!("{name}.html")
}

fn render_page(d: &Drive, folder: &str, files: &[&Entry]) -> String {
    let esc = crate::xmp::escape;
    let date = |u: i64| crate::organize::format_date(u, "YYYY-MM-DD");
    let mut where_ = d.label.clone();
    if !d.location.is_empty() {
        where_ += &format!(" (kept at: {})", d.location);
    }
    let title = if folder.is_empty() { d.label.as_str() } else { folder.rsplit('/').next().unwrap_or(folder) };
    let mut kw: Vec<&str> =
        files.iter().flat_map(|e| e.tags.split_whitespace()).filter(|t| *t != MODEL_MARK).collect::<HashSet<_>>().into_iter().collect();
    kw.sort();
    let seen = d.last_seen.0.map(|t| t.with_timezone(&chrono::Local).format("%Y-%m-%d").to_string()).unwrap_or_else(|| "0001-01-01".into());
    let mut b =
        format!("<!doctype html><html><head><meta charset=\"utf-8\">{MARKER}<title>{} – on {}</title>\n", esc(title), esc(&d.label));
    b += &format!("<meta name=\"keywords\" content=\"{}\"></head><body>\n", esc(&kw.join(", ")));
    b += &format!(
        "<h1>{}</h1>\n<p>Drive: <b>{}</b><br>Folder: {}<br>Catalogued by Drive Atlas; last seen {seen}</p>\n<ul>\n",
        esc(title),
        esc(&where_),
        esc(&format!("/{folder}"))
    );
    for e in files {
        let tags = e.tags.replace(MODEL_MARK, "").replace("  ", " ");
        let when = if e.taken != 0 { e.taken } else { e.mod_time };
        b += &format!("<li>{}", esc(e.name()));
        if !tags.trim().is_empty() {
            b += &format!(" — {}", esc(tags.trim()));
        }
        b += &format!(" <small>({})</small></li>\n", date(when));
    }
    b + "</ul></body></html>\n"
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn words_from_model_answers() {
        assert_eq!(parse_words("A dog, the beach.\n* Sunset; two people"), ["dog", "beach", "sunset", "two-people"]);
        assert_eq!(expand("Suns"), ["suns", "dog"]);
    }
}
