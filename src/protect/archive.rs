//! Backups as one file: tar, tar.gz, tar.zst, tar.bz2, or encrypted
//! (.drive-atlas-backup: gzip inside the vault). Each file's SHA-256 is in
//! manifest.json; restores put back only what is missing and check every file.

use std::collections::BTreeMap;
use std::io::{BufRead, BufReader, Read, Write};
use std::path::{Component, Path, PathBuf};
use std::process::{Child, Stdio};

use anyhow::{anyhow, bail, Result};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

use super::appsreport::{apps_csv, apps_text};
use super::offload::{copy_verified, hash_file, inside};
use super::reinstall::{checklist, host_name, safe, Manifest, Progress, Unique};
use super::status::installed_apps;
use super::sysconfig::sudo_copy_script;
use crate::gotime::GoTime;
use crate::vault;

/// Plain copies in a folder: browsable anywhere, a damaged spot loses one file only.
pub const FORMAT_FOLDER: &str = "folder";
pub const FORMAT_TAR: &str = "tar";
pub const FORMAT_GZIP: &str = "tar.gz";
/// Needs the zstd program.
pub const FORMAT_ZSTD: &str = "tar.zst";
/// Writing needs the bzip2 program.
pub const FORMAT_BZIP2: &str = "tar.bz2";
/// Compressed and encrypted with a password.
pub const FORMAT_VAULT: &str = "encrypted";

pub const VAULT_EXT: &str = "drive-atlas-backup";
pub const LEGACY_VAULT_EXT: &str = "kartbak";
pub const NEED_PASSWORD: &str = "this backup is encrypted: give its password";

pub fn file_ext(format: &str) -> &str {
    if format == FORMAT_VAULT {
        VAULT_EXT
    } else {
        format
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct FormatInfo {
    pub id: &'static str,
    pub note: &'static str,
}

pub const FORMATS: &[FormatInfo] = &[
    FormatInfo {
        id: FORMAT_FOLDER,
        note: "plain copies in a folder – browse them in any file manager; the safest: damage loses only the damaged file",
    },
    FormatInfo { id: FORMAT_TAR, note: "one .tar file, not compressed" },
    FormatInfo {
        id: FORMAT_GZIP, note: "one .tar.gz file, compressed (gzip) – smaller, but a damaged spot can make the rest unreadable"
    },
    FormatInfo { id: FORMAT_ZSTD, note: "one .tar.zst file, compressed fast and small (needs the zstd program)" },
    FormatInfo { id: FORMAT_BZIP2, note: "one .tar.bz2 file, compressed (needs the bzip2 program to write)" },
    FormatInfo {
        id: FORMAT_VAULT,
        note: "one .drive-atlas-backup file, compressed and encrypted with a password – for online storage or drives others can read",
    },
];

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct EncryptedResult {
    pub file: PathBuf,
    pub files: usize,
    pub bytes: i64,
    pub failed: usize,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub errors: Vec<String>,
}

/// A writer that pipes into a program (zstd, bzip2) writing the file.
struct PipeWriter {
    child: Child,
}

impl Write for PipeWriter {
    fn write(&mut self, b: &[u8]) -> std::io::Result<usize> {
        self.child.stdin.as_mut().unwrap().write(b)
    }
    fn flush(&mut self) -> std::io::Result<()> {
        self.child.stdin.as_mut().unwrap().flush()
    }
}

fn external(out: std::fs::File, prog: &str, args: &[&str]) -> Result<PipeWriter> {
    if !crate::diskcheck::on_path(prog) {
        bail!("the {prog} program isn't installed; choose tar.gz, or install {prog}");
    }
    let child = crate::hidecmd::command(prog).args(args).stdin(Stdio::piped()).stdout(out).spawn()?;
    Ok(PipeWriter { child })
}

impl PipeWriter {
    fn finish(mut self) -> Result<()> {
        drop(self.child.stdin.take());
        let st = self.child.wait()?;
        if !st.success() {
            bail!("compressing failed ({st})");
        }
        Ok(())
    }
}

/// The stack of writers under the tar stream.
enum Sink {
    Plain(std::fs::File),
    Gzip(Box<flate2::write::GzEncoder<std::fs::File>>),
    VaultGzip(Box<flate2::write::GzEncoder<vault::Writer<std::fs::File>>>),
    Pipe(PipeWriter),
}

impl Write for Sink {
    fn write(&mut self, b: &[u8]) -> std::io::Result<usize> {
        match self {
            Sink::Plain(w) => w.write(b),
            Sink::Gzip(w) => w.write(b),
            Sink::VaultGzip(w) => w.write(b),
            Sink::Pipe(w) => w.write(b),
        }
    }
    fn flush(&mut self) -> std::io::Result<()> {
        match self {
            Sink::Plain(w) => w.flush(),
            Sink::Gzip(w) => w.flush(),
            Sink::VaultGzip(w) => w.flush(),
            Sink::Pipe(w) => w.flush(),
        }
    }
}

impl Sink {
    fn finish(self) -> Result<()> {
        match self {
            Sink::Plain(f) => f.sync_all()?,
            Sink::Gzip(g) => g.finish()?.sync_all()?,
            Sink::VaultGzip(g) => g.finish()?.finish()?.sync_all()?,
            Sink::Pipe(p) => p.finish()?,
        }
        Ok(())
    }
}

/// One file with everything a before-reinstall backup keeps.
pub fn backup_archive(u: &Unique, dir: &Path, format: &str, password: &str, progress: Progress) -> Result<EncryptedResult> {
    if format == FORMAT_VAULT && password.is_empty() {
        bail!("an encrypted backup needs a password");
    }
    if u.paths.is_empty() {
        bail!(super::NOTHING_TO_SAVE);
    }
    if inside(dir, Path::new(&u.folder)) && !dir.to_string_lossy().contains("drive-atlas") {
        bail!("the backup can't go inside the home folder it backs up; choose another drive");
    }
    if ![FORMAT_TAR, FORMAT_GZIP, FORMAT_ZSTD, FORMAT_BZIP2, FORMAT_VAULT].contains(&format) {
        bail!("unknown format {format:?}");
    }
    std::fs::create_dir_all(dir)?;
    let base = format!("{}-{}", safe(&host_name()), chrono::Local::now().format("%Y-%m-%d"));
    let mut out = dir.join(format!("{base}.{}", file_ext(format)));
    let mut n = 2;
    while out.exists() {
        out = dir.join(format!("{base}-{n}.{format}"));
        n += 1;
    }
    let part = PathBuf::from(format!("{}.part", out.display()));
    let mut res = EncryptedResult { file: out.clone(), ..Default::default() };
    let r = (|| -> Result<()> {
        let mut o = std::fs::OpenOptions::new();
        o.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            o.mode(0o600);
        }
        let f = o.open(&part)?;
        let level = flate2::Compression::default();
        let sink = match format {
            FORMAT_VAULT => Sink::VaultGzip(Box::new(flate2::write::GzEncoder::new(vault::Writer::new(f, password)?, level))),
            FORMAT_GZIP => Sink::Gzip(Box::new(flate2::write::GzEncoder::new(f, level))),
            FORMAT_ZSTD => Sink::Pipe(external(f, "zstd", &["-q", "-c", "-T0"])?),
            FORMAT_BZIP2 => Sink::Pipe(external(f, "bzip2", &["-c"])?),
            _ => Sink::Plain(f),
        };
        let mut tw = tar::Builder::new(sink);
        write_tar(&mut tw, u, &mut res, progress)?;
        tw.into_inner()?.finish()?;
        std::fs::rename(&part, &out)?;
        Ok(())
    })();
    if let Err(e) = r {
        let _ = std::fs::remove_file(&part);
        return Err(e);
    }
    let how = format!("drive-atlas reinstall restore \"{}\"", out.display());
    let _ = std::fs::write(
        dir.join("README – Drive Atlas backup.txt"),
        format!(
            "Files here were saved by Drive Atlas before reinstalling a computer.\n.drive-atlas-backup files are encrypted: without the password they can't be read.\n.tar, .tar.gz, .tar.zst and .tar.bz2 files open with 7-Zip, PeaZip, The Unarchiver, Ark or tar.\n\nRestore (only puts back what is missing, checks every file):\n\n    {how}\n\nor in the window app: Protect → Backups. The checklist and the list of programs are inside.\n"
        ),
    );
    Ok(res)
}

fn header(name: &str, size: u64, mode: u32, mtime: u64) -> tar::Header {
    let mut h = tar::Header::new_gnu();
    h.set_size(size);
    h.set_mode(mode);
    h.set_mtime(mtime);
    h.set_entry_type(tar::EntryType::Regular);
    let _ = name; // the name is set by append_data (long names get a GNU extension)
    h
}

fn now_secs() -> u64 {
    chrono::Utc::now().timestamp() as u64
}

fn write_tar<W: Write>(tw: &mut tar::Builder<W>, u: &Unique, res: &mut EncryptedResult, mut progress: Progress) -> Result<()> {
    let mut man =
        Manifest { made: GoTime::now(), host: crate::drives::hostname(), home: u.folder.clone(), version: 1, ..Default::default() };
    let text = |tw: &mut tar::Builder<W>, name: &str, body: &str, mode: u32| -> Result<()> {
        let mut h = header(name, body.len() as u64, mode, now_secs());
        tw.append_data(&mut h, name, body.as_bytes())?;
        Ok(())
    };
    text(tw, "CHECKLIST.txt", &checklist(u), 0o644)?;
    if !u.apps.is_empty() {
        text(tw, "INSTALLED-APPS.txt", &apps_text(&u.apps, true), 0o644)?;
        text(tw, "installed-apps.csv", &apps_csv(&u.apps), 0o644)?;
        text(tw, "installed-apps.json", &serde_json::to_string_pretty(&u.apps)?, 0o644)?;
    }
    text(tw, "INSTALLED-PROGRAMS.txt", &installed_apps(), 0o644)?;
    let (before, after) = crate::apps::scripts(&u.apps);
    for (name, body) in [
        ("save-before-reinstall.sh", before),
        ("reinstall-apps.sh", after),
        ("copy-system-settings-with-sudo.sh", sudo_copy_script(&u.system)),
    ] {
        if !body.is_empty() {
            text(tw, name, &body, 0o755)?;
        }
    }
    for f in u.system.iter().filter(|f| f.readable) {
        match std::fs::read(&f.path) {
            Ok(b) => {
                let name = format!("system-config{}", f.path);
                let mut h = header(&name, b.len() as u64, 0o600, now_secs());
                tw.append_data(&mut h, &name, &b[..])?;
            }
            Err(e) => res.errors.push(format!("{}: {e}", f.path)),
        }
    }
    for (i, rel) in u.paths.iter().enumerate() {
        if let Some(p) = progress.as_mut() {
            p(i + 1, u.paths.len(), rel);
        }
        let src = Path::new(&u.folder).join(rel);
        let mut input = match std::fs::File::open(&src) {
            Ok(f) => f,
            Err(e) => {
                res.failed += 1;
                res.errors.push(format!("{rel}: {e}"));
                continue;
            }
        };
        let Some(m) = input.metadata().ok().filter(|m| m.is_file()) else { continue };
        #[cfg(unix)]
        let mode = std::os::unix::fs::PermissionsExt::mode(&m.permissions()) & 0o777;
        #[cfg(not(unix))]
        let mode = 0o644;
        let mtime = m.modified().ok().and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok()).map(|d| d.as_secs()).unwrap_or(0);
        let size = m.len();
        let mut h = header(rel, size, mode, mtime);
        // Hash while copying; a file that shrinks while being read is padded and reported.
        let mut hasher = Sha256::new();
        let mut copied = 0u64;
        let reader = HashingReader { inner: (&mut input).take(size), hasher: &mut hasher, n: &mut copied };
        let padded = reader.chain(std::io::repeat(0)).take(size);
        tw.append_data(&mut h, format!("home/{rel}"), padded)?;
        if copied != size {
            res.failed += 1;
            res.errors.push(format!("{rel}: changed while it was being backed up"));
            continue;
        }
        man.files.insert(rel.clone(), hex::encode(hasher.finalize()));
        res.files += 1;
        res.bytes += size as i64;
    }
    let mb = serde_json::to_string_pretty(&man)?;
    text(tw, "manifest.json", &mb, 0o644)?;
    tw.finish()?;
    Ok(())
}

struct HashingReader<'a, R: Read> {
    inner: R,
    hasher: &'a mut Sha256,
    n: &'a mut u64,
}

impl<R: Read> Read for HashingReader<'_, R> {
    fn read(&mut self, b: &mut [u8]) -> std::io::Result<usize> {
        let k = self.inner.read(b)?;
        self.hasher.update(&b[..k]);
        *self.n += k as u64;
        Ok(k)
    }
}

/// Opens a backup file for reading its tar stream (any format, by its content).
fn open_archive(file: &Path, password: &str) -> Result<Box<dyn Read>> {
    let mut br = BufReader::new(std::fs::File::open(file)?);
    let head = br.fill_buf()?.get(..8).unwrap_or(&[]).to_vec();
    if head == b"KARTVLT1" {
        if password.is_empty() {
            bail!(NEED_PASSWORD);
        }
        let mut inner = BufReader::new(vault::Reader::new(br, password)?);
        let h = inner.fill_buf()?.to_vec();
        if h.len() >= 2 && h[0] == 0x1f && h[1] == 0x8b {
            return Ok(Box::new(flate2::read::GzDecoder::new(inner)));
        }
        return Ok(Box::new(inner));
    }
    if head.len() >= 2 && head[0] == 0x1f && head[1] == 0x8b {
        return Ok(Box::new(flate2::read::MultiGzDecoder::new(br)));
    }
    if head.starts_with(b"BZh") {
        return Ok(Box::new(bzip2::read::MultiBzDecoder::new(br)));
    }
    if head.starts_with(&[0x28, 0xb5, 0x2f, 0xfd]) {
        if !crate::diskcheck::on_path("zstd") {
            bail!("this backup is compressed with zstandard: install the zstd program to open it");
        }
        let mut child = crate::hidecmd::command("zstd").args(["-d", "-c", "-q"]).arg(file).stdout(Stdio::piped()).spawn()?;
        let out = child.stdout.take().ok_or_else(|| anyhow!("zstd"))?;
        return Ok(Box::new(ChildReader { out, child }));
    }
    Ok(Box::new(br))
}

struct ChildReader {
    out: std::process::ChildStdout,
    child: Child,
}

impl Read for ChildReader {
    fn read(&mut self, b: &mut [u8]) -> std::io::Result<usize> {
        self.out.read(b)
    }
}

impl Drop for ChildReader {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
    }
}

pub fn is_archive(p: &Path) -> bool {
    std::fs::metadata(p).is_ok_and(|m| !m.is_dir())
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct BackupEntry {
    /// Relative to the home folder.
    pub path: String,
    pub size: i64,
    #[serde(rename = "mtime")]
    pub mod_time: i64,
    /// A plain-folder backup whose copy no longer matches the manifest.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub edited: bool,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct BackupInfo {
    pub path: PathBuf,
    pub format: String,
    pub made: GoTime,
    pub host: String,
    #[serde(rename = "oldHome")]
    pub old_home: String,
    pub files: Option<Vec<BackupEntry>>,
    pub bytes: i64,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub checklist: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub programs: String,
}

pub fn format_of(p: &Path) -> String {
    if !is_archive(p) {
        return FORMAT_FOLDER.into();
    }
    let low = p.to_string_lossy().to_lowercase();
    if low.ends_with(&format!(".{VAULT_EXT}")) || low.ends_with(&format!(".{LEGACY_VAULT_EXT}")) {
        return FORMAT_VAULT.into();
    }
    [FORMAT_GZIP, FORMAT_ZSTD, FORMAT_BZIP2, FORMAT_TAR]
        .iter()
        .find(|f| low.ends_with(&format!(".{f}")))
        .map(|f| f.to_string())
        .unwrap_or_else(|| "archive".into())
}

fn read_text(r: impl Read, limit: u64) -> String {
    let mut b = Vec::new();
    let _ = r.take(limit).read_to_end(&mut b);
    String::from_utf8_lossy(&b).into_owned()
}

/// What a backup holds.
pub fn inspect(p: &Path, password: &str) -> Result<BackupInfo> {
    let mut info = BackupInfo { path: p.to_path_buf(), format: format_of(p), ..Default::default() };
    let mut files = Vec::new();
    if info.format == FORMAT_FOLDER {
        let b = std::fs::read(p.join("manifest.json")).map_err(|_| anyhow!("no manifest.json there: not a Drive Atlas backup folder"))?;
        let man: Manifest = serde_json::from_slice(&b)?;
        (info.made, info.host, info.old_home) = (man.made, man.host, man.home);
        for (rel, sum) in &man.files {
            let fp = p.join("home").join(rel);
            let Ok(m) = std::fs::metadata(&fp) else { continue };
            let mtime =
                m.modified().ok().and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok()).map(|d| d.as_secs() as i64).unwrap_or(0);
            let edited = hash_file(&fp).is_ok_and(|g| g != *sum);
            info.bytes += m.len() as i64;
            files.push(BackupEntry { path: rel.clone(), size: m.len() as i64, mod_time: mtime, edited });
        }
        info.checklist = std::fs::read_to_string(p.join("CHECKLIST.txt")).unwrap_or_default();
        info.programs = std::fs::read_to_string(p.join("INSTALLED-PROGRAMS.txt")).unwrap_or_default();
    } else {
        let mut ar = tar::Archive::new(open_archive(p, password)?);
        for e in ar.entries()? {
            let mut e = e.map_err(|e| anyhow!("the backup is damaged: {e}"))?;
            let name = e.path()?.to_string_lossy().into_owned();
            match name.as_str() {
                "manifest.json" => {
                    if let Ok(man) = serde_json::from_str::<Manifest>(&read_text(&mut e, 64 << 20)) {
                        (info.made, info.host, info.old_home) = (man.made, man.host, man.home);
                    }
                }
                "CHECKLIST.txt" => info.checklist = read_text(&mut e, 4 << 20),
                "INSTALLED-PROGRAMS.txt" => info.programs = read_text(&mut e, 4 << 20),
                n if n.starts_with("home/") && e.header().entry_type().is_file() => {
                    let size = e.header().size()? as i64;
                    info.bytes += size;
                    files.push(BackupEntry { path: n[5..].into(), size, mod_time: e.header().mtime().unwrap_or(0) as i64, edited: false });
                }
                _ => {}
            }
        }
    }
    files.sort_by(|a, b| a.path.cmp(&b.path));
    info.files = Some(files);
    Ok(info)
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct RestoreResult {
    pub restored: usize,
    pub present: usize,
    /// A different file was in the way; left alone.
    pub kept: usize,
    /// Copies changed since the backup (plain folders).
    pub edited: usize,
    pub failed: usize,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub errors: Vec<String>,
}

#[derive(Default)]
pub struct RestoreOptions<'a> {
    pub password: String,
    /// Restore only these paths (files or folders, relative to the home folder).
    pub only: Vec<String>,
    /// Plain folders: restore copies changed since the backup, as they are now.
    pub accept_edited: bool,
    /// Restore into this folder instead of the home folder.
    pub to: Option<PathBuf>,
    pub progress: Progress<'a>,
}

fn selected(rel: &str, only: &[String]) -> bool {
    only.is_empty()
        || only.iter().any(|o| {
            let o = o.trim_matches('/');
            o.is_empty() || rel == o || rel.starts_with(&format!("{o}/"))
        })
}

/// A relative path that stays inside the folder ("a/../../x" is refused).
fn safe_rel(rel: &str) -> Option<PathBuf> {
    let p = Path::new(rel);
    if rel.contains("..") || p.is_absolute() || p.components().any(|c| !matches!(c, Component::Normal(_))) || rel.is_empty() {
        return None;
    }
    Some(p.to_path_buf())
}

pub fn restore_any(backup: &Path, home: &Path, opt: RestoreOptions) -> Result<RestoreResult> {
    let home = opt.to.clone().unwrap_or_else(|| home.to_path_buf());
    if format_of(backup) == FORMAT_FOLDER {
        return restore_folder(backup, &home, opt);
    }
    let r = open_archive(backup, &opt.password)?;
    restore_tar(r, &home, opt)
}

fn restore_folder(dir: &Path, home: &Path, mut opt: RestoreOptions) -> Result<RestoreResult> {
    let b = std::fs::read(dir.join("manifest.json"))
        .map_err(|_| anyhow!("no manifest.json there: give the folder made by `drive-atlas reinstall backup`"))?;
    let man: Manifest = serde_json::from_slice(&b)?;
    let rels: Vec<&String> = man.files.keys().filter(|r| selected(r, &opt.only)).collect();
    let mut res = RestoreResult::default();
    for (i, rel) in rels.iter().enumerate() {
        let Some(r) = safe_rel(rel) else {
            res.failed += 1;
            continue;
        };
        let src = dir.join("home").join(&r);
        let Ok(sum) = hash_file(&src) else {
            res.failed += 1;
            res.errors.push(format!("{rel}: the backup copy is missing"));
            continue;
        };
        if sum != man.files[*rel] {
            if !opt.accept_edited {
                res.failed += 1;
                res.edited += 1;
                res.errors.push(format!("{rel}: changed since the backup (edited, or damaged) – restore it anyway with “accept edited”"));
                continue;
            }
            res.edited += 1;
        }
        match copy_verified(&src, &home.join(&r), &sum) {
            Err(e) if e.to_string().contains("different file") => res.kept += 1,
            Err(e) => {
                res.failed += 1;
                res.errors.push(format!("{rel}: {e}"));
            }
            Ok(st) if st == "already there" => res.present += 1,
            Ok(_) => res.restored += 1,
        }
        if let Some(p) = opt.progress.as_mut() {
            p(i + 1, rels.len(), rel);
        }
    }
    Ok(res)
}

fn restore_tar(r: Box<dyn Read>, home: &Path, mut opt: RestoreOptions) -> Result<RestoreResult> {
    struct Staged {
        tmp: PathBuf,
        dst: PathBuf,
        rel: String,
        sum: String,
    }
    let mut parts: Vec<Staged> = Vec::new();
    let cleanup = |parts: &[Staged]| {
        for p in parts {
            let _ = std::fs::remove_file(&p.tmp);
        }
    };
    let mut res = RestoreResult::default();
    let mut man: Option<Manifest> = None;
    let mut extras: BTreeMap<String, String> = BTreeMap::new();
    let mut ar = tar::Archive::new(r);
    let entries = ar.entries()?;
    for e in entries {
        let mut e = match e {
            Ok(e) => e,
            Err(err) => {
                cleanup(&parts);
                bail!("the backup is damaged: {err}");
            }
        };
        if !e.header().entry_type().is_file() {
            continue;
        }
        let name = e.path()?.to_string_lossy().replace('\\', "/");
        if name == "manifest.json" {
            man = serde_json::from_str(&read_text(&mut e, 64 << 20)).ok();
            continue;
        }
        let Some(rel) = name.strip_prefix("home/").map(String::from) else {
            extras.insert(name.clone(), read_text(&mut e, 16 << 20));
            continue;
        };
        if !selected(&rel, &opt.only) {
            continue;
        }
        let Some(r) = safe_rel(&rel) else {
            res.failed += 1;
            continue;
        };
        let dst = home.join(&r);
        if dst.exists() {
            if let Ok(s) = hash_file(&dst) {
                let mut h = Sha256::new();
                std::io::copy(&mut e, &mut h)?;
                if s == hex::encode(h.finalize()) {
                    res.present += 1;
                } else {
                    res.kept += 1;
                }
                continue;
            }
        }
        if let Err(err) = std::fs::create_dir_all(dst.parent().unwrap()) {
            res.failed += 1;
            res.errors.push(format!("{rel}: {err}"));
            continue;
        }
        let tmp = PathBuf::from(format!("{}.drive-atlas-part", dst.display()));
        let mut out = match std::fs::OpenOptions::new().write(true).create_new(true).open(&tmp) {
            Ok(f) => f,
            Err(err) => {
                res.failed += 1;
                res.errors.push(format!("{rel}: {err}"));
                continue;
            }
        };
        let mut h = Sha256::new();
        let mut buf = vec![0u8; 1 << 16];
        let copied = loop {
            match e.read(&mut buf) {
                Ok(0) => break Ok(()),
                Ok(k) => {
                    h.update(&buf[..k]);
                    if let Err(err) = out.write_all(&buf[..k]) {
                        break Err(err);
                    }
                }
                Err(err) => break Err(err),
            }
        };
        drop(out);
        if let Err(err) = copied {
            let _ = std::fs::remove_file(&tmp);
            cleanup(&parts);
            return Err(err.into());
        }
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = e.header().mode().unwrap_or(0o644) & 0o777 | 0o600;
            let _ = std::fs::set_permissions(&tmp, std::fs::Permissions::from_mode(mode));
        }
        if let Ok(mt) = e.header().mtime() {
            let t = std::time::UNIX_EPOCH + std::time::Duration::from_secs(mt);
            let _ = std::fs::File::options().write(true).open(&tmp).and_then(|f| f.set_modified(t));
        }
        parts.push(Staged { tmp, dst, rel: rel.clone(), sum: hex::encode(h.finalize()) });
        if let Some(p) = opt.progress.as_mut() {
            p(parts.len(), 0, &rel);
        }
    }
    let Some(man) = man else {
        cleanup(&parts);
        bail!("the backup has no manifest; it is incomplete");
    };
    for p in parts {
        let want = man.files.get(&p.rel).map(|s| s.as_str()).unwrap_or("");
        if want.is_empty() || want != p.sum {
            let _ = std::fs::remove_file(&p.tmp);
            res.failed += 1;
            res.errors.push(format!("{}: checksum doesn't match the manifest", p.rel));
        } else if p.dst.exists() {
            let _ = std::fs::remove_file(&p.tmp);
            res.kept += 1;
        } else if let Err(err) = std::fs::rename(&p.tmp, &p.dst) {
            let _ = std::fs::remove_file(&p.tmp);
            res.failed += 1;
            res.errors.push(format!("{}: {err}", p.rel));
        } else {
            res.restored += 1;
        }
    }
    // The checklist and program list next to the restored files, to read.
    for (name, body) in extras.into_iter().filter(|(n, _)| !n.contains('/')) {
        let p = home.join(format!("Drive Atlas restore – {name}"));
        if !p.exists() {
            let _ = std::fs::write(p, body);
        }
    }
    Ok(res)
}
