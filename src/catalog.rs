//! The catalog: what is known about every drive and every file on it.
//!
//! On disk (the same as the Go version):
//!   drives.json               the drives, sorted by label
//!   files/<drive id>.jsonl.gz one JSON object per file or folder
//!   thumbs/<drive id>/…       previews
//!   favorites.json            bookmarks

use std::collections::HashMap;
use std::fs;
use std::io::{BufRead, BufReader, BufWriter, Write};
use std::path::{Path, PathBuf};
use std::sync::Mutex;

use anyhow::{anyhow, bail, Context, Result};
use flate2::{read::GzDecoder, write::GzEncoder, Compression};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use sha2::Digest;

use crate::gotime::GoTime;

fn is_false(b: &bool) -> bool {
    !*b
}
fn is_zero_u64(n: &u64) -> bool {
    *n == 0
}
fn is_zero_i64(n: &i64) -> bool {
    *n == 0
}
fn is_zero_i32(n: &i32) -> bool {
    *n == 0
}

/// A drive (or a folder on this computer) in the catalog.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Drive {
    pub id: String,
    pub label: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub location: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub notes: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub color: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub role: String,
    #[serde(default, rename = "volumeName", skip_serializing_if = "String::is_empty")]
    pub volume_name: String,
    #[serde(default, rename = "fsType", skip_serializing_if = "String::is_empty")]
    pub fs_type: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub uuid: String,
    #[serde(default, rename = "hardwareId", skip_serializing_if = "String::is_empty")]
    pub hardware_id: String,
    #[serde(default, skip_serializing_if = "is_zero_u64")]
    pub capacity: u64,
    #[serde(default, rename = "hasMarker")]
    pub has_marker: bool,
    #[serde(default, rename = "lastMount", skip_serializing_if = "String::is_empty")]
    pub last_mount: String,
    #[serde(default, rename = "lastSeen")]
    pub last_seen: GoTime,
    #[serde(default, rename = "lastScan")]
    pub last_scan: GoTime,
    #[serde(default, rename = "fileCount")]
    pub file_count: i64,
    #[serde(default, rename = "totalBytes")]
    pub total_bytes: u64,
    #[serde(default, rename = "scanRoot", skip_serializing_if = "String::is_empty")]
    pub scan_root: String,
    #[serde(default, rename = "freeBytes", skip_serializing_if = "is_zero_u64")]
    pub free_bytes: u64,
    #[serde(default, rename = "thumbMode", skip_serializing_if = "String::is_empty")]
    pub thumb_mode: String,
    #[serde(default, rename = "noAutoSync", skip_serializing_if = "is_false")]
    pub no_auto_sync: bool,
    /// A folder on this computer's own disk catalogued on its own (absolute path).
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub folder: String,
    /// The computer a folder entry belongs to.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub host: String,
    #[serde(default, rename = "createdAt")]
    pub created_at: GoTime,
    /// The last scan was interrupted (drive unplugged, program closed): it
    /// continues the next time the drive is connected.
    #[serde(default, rename = "scanUnfinished", skip_serializing_if = "is_false")]
    pub scan_unfinished: bool,
    /// Fields this version doesn't know (written by a newer version): kept as they are.
    #[serde(flatten)]
    pub extra: Map<String, Value>,
}

impl Drive {
    pub fn is_folder(&self) -> bool {
        !self.folder.is_empty()
    }
}

/// One file or folder on a drive. Paths are slash-separated and relative to
/// the drive root (or scan root), e.g. "DCIM/100CANON/IMG_0001.JPG".
#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Entry {
    #[serde(rename = "p")]
    pub path: String,
    #[serde(rename = "s", default, skip_serializing_if = "is_zero_i64")]
    pub size: i64,
    /// Modified, unix seconds.
    #[serde(rename = "m", default, skip_serializing_if = "is_zero_i64")]
    pub mod_time: i64,
    /// Created (birth time), unix seconds; 0 where the file system doesn't record it.
    #[serde(rename = "cr", default, skip_serializing_if = "is_zero_i64")]
    pub created: i64,
    #[serde(rename = "d", default, skip_serializing_if = "is_false")]
    pub is_dir: bool,
    #[serde(rename = "q", default, skip_serializing_if = "String::is_empty")]
    pub quick_hash: String,
    #[serde(rename = "h", default, skip_serializing_if = "String::is_empty")]
    pub hash: String,
    /// Photo capture time (EXIF), unix seconds.
    #[serde(rename = "t", default, skip_serializing_if = "is_zero_i64")]
    pub taken: i64,
    #[serde(rename = "c", default, skip_serializing_if = "String::is_empty")]
    pub camera: String,
    #[serde(rename = "th", default, skip_serializing_if = "is_false")]
    pub thumb: bool,
    #[serde(rename = "ph", default, skip_serializing_if = "String::is_empty")]
    pub phash: String,
    #[serde(rename = "tg", default, skip_serializing_if = "String::is_empty")]
    pub tags: String,
    /// 1–5 stars, -1 rejected.
    #[serde(rename = "rt", default, skip_serializing_if = "is_zero_i32")]
    pub rating: i32,
    #[serde(rename = "lb", default, skip_serializing_if = "String::is_empty")]
    pub label: String,
    #[serde(rename = "xp", default, skip_serializing_if = "is_false")]
    pub xmp_pending: bool,
}

impl Entry {
    /// The last path element.
    pub fn name(&self) -> &str {
        self.path.rsplit('/').next().unwrap_or(&self.path)
    }
    /// The parent folder ("" for the root).
    pub fn dir(&self) -> &str {
        match self.path.rfind('/') {
            Some(i) => &self.path[..i],
            None => "",
        }
    }
    /// Lower-case extension without the dot.
    pub fn ext(&self) -> String {
        let n = self.name();
        match n.rfind('.') {
            Some(i) if i + 1 < n.len() => n[i + 1..].to_lowercase(),
            _ => String::new(),
        }
    }
}

/// A bookmarked file or folder.
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Favorite {
    #[serde(rename = "driveId")]
    pub drive_id: String,
    pub path: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub note: String,
    pub added: GoTime,
}

/// The catalog on disk.
pub struct Store {
    pub home: PathBuf,
    drives: Mutex<Vec<Drive>>,
    entries: Mutex<HashMap<String, std::sync::Arc<Vec<Entry>>>>,
}

/// The catalog folder: $DRIVE_ATLAS_HOME, or the user config folder +
/// "drive-atlas" (~/.config/drive-atlas, ~/Library/Application Support/drive-atlas,
/// %AppData%\drive-atlas) – the same as the Go version.
pub fn default_home() -> Result<PathBuf> {
    for var in ["DRIVE_ATLAS_HOME", "KART_HOME"] {
        if let Ok(h) = std::env::var(var) {
            if !h.is_empty() {
                return Ok(PathBuf::from(h));
            }
        }
    }
    let base = dirs::config_dir().or_else(|| dirs::home_dir().map(|h| h.join(".config"))).ok_or_else(|| anyhow!("no home folder"))?;
    Ok(base.join("drive-atlas"))
}

impl Store {
    /// Opens (creating if needed) the catalog at home.
    pub fn open(home: impl Into<PathBuf>) -> Result<Store> {
        let home = home.into();
        fs::create_dir_all(home.join("files"))?;
        fs::create_dir_all(home.join("thumbs"))?;
        let s = Store { home, drives: Mutex::new(Vec::new()), entries: Mutex::new(HashMap::new()) };
        *s.drives.lock().unwrap() = s.load_drives()?;
        Ok(s)
    }

    fn drives_file(&self) -> PathBuf {
        self.home.join("drives.json")
    }

    fn load_drives(&self) -> Result<Vec<Drive>> {
        match fs::read(self.drives_file()) {
            Ok(b) => serde_json::from_slice::<Option<Vec<Drive>>>(&b)
                .map(|v| v.unwrap_or_default())
                .with_context(|| format!("catalog: reading {}", self.drives_file().display())),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(Vec::new()),
            Err(e) => Err(e.into()),
        }
    }

    /// Re-reads drives.json (after another process changed it).
    pub fn reload(&self) -> Result<()> {
        *self.drives.lock().unwrap() = self.load_drives()?;
        Ok(())
    }

    fn save_drives(&self, ds: &mut Vec<Drive>) -> Result<()> {
        ds.sort_by_key(|d| d.label.to_lowercase());
        let b = serde_json::to_vec_pretty(ds)?;
        write_atomic(&self.drives_file(), &b)
    }

    /// All drives, sorted by label.
    pub fn drives(&self) -> Vec<Drive> {
        let mut v = self.drives.lock().unwrap().clone();
        v.sort_by_key(|d| d.label.to_lowercase());
        v
    }

    pub fn drive(&self, id: &str) -> Option<Drive> {
        self.drives.lock().unwrap().iter().find(|d| d.id == id).cloned()
    }

    /// Resolves what a person typed: exact ID, ID prefix (≥4 characters),
    /// exact label (any case) or a unique label prefix.
    pub fn find_drive(&self, reference: &str) -> Result<Drive> {
        let ds = self.drives();
        let r = reference.trim().to_lowercase();
        if r.is_empty() {
            bail!("empty drive reference");
        }
        if let Some(d) = ds.iter().find(|d| d.id == reference || d.label.to_lowercase() == r) {
            return Ok(d.clone());
        }
        let matches: Vec<&Drive> =
            ds.iter().filter(|d| (r.len() >= 4 && d.id.starts_with(&r)) || d.label.to_lowercase().starts_with(&r)).collect();
        match matches.len() {
            1 => Ok(matches[0].clone()),
            0 => bail!("no drive matches {reference:?} (see `drive-atlas drives`)"),
            _ => bail!("{reference:?} matches several drives: {}", matches.iter().map(|d| d.label.as_str()).collect::<Vec<_>>().join(", ")),
        }
    }

    /// Inserts or updates a drive.
    pub fn put_drive(&self, mut d: Drive) -> Result<()> {
        if d.created_at.is_zero() {
            d.created_at = GoTime::now();
        }
        let mut ds = self.drives.lock().unwrap();
        match ds.iter_mut().find(|o| o.id == d.id) {
            Some(o) => *o = d,
            None => ds.push(d),
        }
        self.save_drives(&mut ds)
    }

    /// Changes a stored drive and saves.
    pub fn update_drive(&self, id: &str, f: impl FnOnce(&mut Drive)) -> Result<()> {
        let mut ds = self.drives.lock().unwrap();
        let d = ds.iter_mut().find(|d| d.id == id).ok_or_else(|| anyhow!("unknown drive {id}"))?;
        f(d);
        self.save_drives(&mut ds)
    }

    /// Forgets a drive, its file list and previews. Nothing on the drive is touched.
    pub fn remove_drive(&self, id: &str) -> Result<()> {
        let mut ds = self.drives.lock().unwrap();
        let before = ds.len();
        ds.retain(|d| d.id != id);
        if ds.len() == before {
            bail!("unknown drive {id}");
        }
        self.entries.lock().unwrap().remove(id);
        let _ = fs::remove_file(self.entries_file(id));
        let _ = fs::remove_dir_all(self.home.join("thumbs").join(id));
        self.save_drives(&mut ds)
    }

    fn entries_file(&self, id: &str) -> PathBuf {
        self.home.join("files").join(format!("{id}.jsonl.gz"))
    }

    /// All files and folders of a drive (cached after the first load).
    pub fn entries(&self, id: &str) -> Result<std::sync::Arc<Vec<Entry>>> {
        if let Some(e) = self.entries.lock().unwrap().get(id) {
            return Ok(e.clone());
        }
        let p = self.entries_file(id);
        let f = match fs::File::open(&p) {
            Ok(f) => f,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Default::default()),
            Err(e) => return Err(e.into()),
        };
        let mut out = Vec::new();
        for (i, line) in BufReader::new(GzDecoder::new(f)).lines().enumerate() {
            let line = line?;
            if line.trim().is_empty() {
                continue;
            }
            let e: Entry = serde_json::from_str(&line).with_context(|| format!("catalog: corrupt line {} in {}", i + 1, p.display()))?;
            out.push(e);
        }
        let arc = std::sync::Arc::new(out);
        self.entries.lock().unwrap().insert(id.to_string(), arc.clone());
        Ok(arc)
    }

    /// Replaces the file list of a drive.
    pub fn save_entries(&self, id: &str, mut entries: Vec<Entry>) -> Result<()> {
        entries.sort_by(|a, b| a.path.cmp(&b.path));
        let p = self.entries_file(id);
        let tmp = p.with_extension("gz.tmp");
        {
            let f = fs::File::create(&tmp)?;
            let mut w = BufWriter::new(GzEncoder::new(f, Compression::default()));
            for e in &entries {
                serde_json::to_writer(&mut w, e)?;
                w.write_all(b"\n")?;
            }
            w.into_inner().map_err(|e| e.into_error())?.finish()?.sync_all()?;
        }
        fs::rename(&tmp, &p)?;
        self.entries.lock().unwrap().insert(id.to_string(), std::sync::Arc::new(entries));
        Ok(())
    }

    /// Where the preview of a path on a drive is kept (as in the Go version).
    pub fn thumb_path(&self, drive_id: &str, rel: &str) -> PathBuf {
        let sum = sha1_8(rel.as_bytes());
        self.home.join("thumbs").join(drive_id).join(format!("{sum}.jpg"))
    }

    /// Where the cover picture of a folder is kept.
    pub fn folder_cover_path(&self, drive_id: &str, dir: &str) -> PathBuf {
        self.thumb_path(drive_id, &format!("folder:{dir}"))
    }

    fn favorites_file(&self) -> PathBuf {
        self.home.join("favorites.json")
    }

    /// Bookmarks, newest first.
    pub fn favorites(&self) -> Vec<Favorite> {
        let mut fs: Vec<Favorite> = fs::read(self.favorites_file())
            .ok()
            .and_then(|b| serde_json::from_slice::<Option<Vec<Favorite>>>(&b).ok().flatten())
            .unwrap_or_default();
        fs.sort_by_key(|f| std::cmp::Reverse(f.added));
        fs
    }

    /// Adds (on) or removes a bookmark.
    pub fn set_favorite(&self, drive_id: &str, path: &str, note: &str, on: bool) -> Result<()> {
        let mut fs = self.favorites();
        fs.retain(|f| !(f.drive_id == drive_id && f.path == path));
        if on {
            fs.push(Favorite { drive_id: drive_id.into(), path: path.into(), note: note.into(), added: GoTime::now() });
        }
        write_atomic(&self.favorites_file(), &serde_json::to_vec_pretty(&fs)?)
    }
}

/// First 8 bytes of SHA-1, hex – the Go version's thumbnail file names.
fn sha1_8(b: &[u8]) -> String {
    // SHA-1 isn't in sha2; a tiny implementation keeps the names identical.
    let d = crate::hash::sha1(b);
    hex::encode(&d[..8])
}

pub(crate) fn write_atomic(p: &Path, data: &[u8]) -> Result<()> {
    let tmp = p.with_extension("tmp");
    fs::write(&tmp, data)?;
    fs::rename(&tmp, p)?;
    Ok(())
}

/// SHA-256 helper used by tests and hashing.
pub fn sha256_hex(b: &[u8]) -> String {
    hex::encode(sha2::Sha256::digest(b))
}

/// One logged file operation (journal.jsonl).
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct JournalRecord {
    pub time: GoTime,
    pub op: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub drive: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub from: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub to: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub batch: String,
}

impl Store {
    /// Appends records to the undo journal.
    pub fn append_journal(&self, recs: &[JournalRecord]) -> Result<()> {
        let mut f = fs::OpenOptions::new().create(true).append(true).open(self.home.join("journal.jsonl"))?;
        for r in recs {
            let mut r = r.clone();
            if r.time.is_zero() {
                r.time = GoTime::now();
            }
            serde_json::to_writer(&mut f, &r)?;
            f.write_all(b"\n")?;
        }
        Ok(())
    }
}

/// A preview file exists and isn't empty.
pub fn has_thumb(p: &Path) -> bool {
    fs::metadata(p).is_ok_and(|m| m.len() > 0)
}
