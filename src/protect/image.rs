//! Disk images (.img, .dd, .iso, .vhd): unpacking, opening read-only,
//! finding the old home folders in them and bringing files home, checked.

use std::path::{Path, PathBuf};
use std::sync::LazyLock;

use anyhow::{anyhow, bail, Result};
use regex::Regex;
use serde::{Deserialize, Serialize};

use super::offload::{copy_verified, hash_file, inside};
use super::places::{in_location, name_match};
use super::reinstall::{cache_name, Progress};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Mounted {
    pub image: PathBuf,
    /// /dev/loop5, /dev/disk7, or the image on Windows.
    pub device: String,
    /// Where its partitions are mounted.
    pub volumes: Vec<String>,
}

pub fn is_clonezilla(dir: &Path) -> bool {
    if !dir.join("disk").exists() || !dir.join("parts").exists() {
        return false;
    }
    let ptcl =
        std::fs::read_dir(dir).map(|rd| rd.flatten().any(|e| name_match("*-ptcl-img*", &e.file_name().to_string_lossy()))).unwrap_or(false);
    ptcl || dir.join("clonezilla-img").exists()
}

pub const CLONEZILLA_HELP: &str = "This is a Clonezilla image (partclone format): files can't be read from it directly. Restore it with Clonezilla or Rescuezilla (onto a disk, or onto a smaller disk with expert options -icds -k1 after shrinking with GParted), or turn one partition into a raw image with  cat sda1.*-ptcl-img.gz.* | gzip -d | partclone.restore -W -s - -o sda1.img  and open that .img here.";

static COMPRESSED: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"(?i)\.(img|dd|raw|bin)\.(gz|bz2|zst)$").unwrap());

/// Runs a program; (ok, stdout+stderr).
fn combined(prog: &str, args: &[&str]) -> (bool, String) {
    match crate::hidecmd::command(prog).args(args).output() {
        Ok(o) => (o.status.success(), format!("{}{}", String::from_utf8_lossy(&o.stdout), String::from_utf8_lossy(&o.stderr))),
        Err(e) => (false, e.to_string()),
    }
}

/// Unpacks an .img.gz / .img.bz2 / .img.zst next to `dir`; returns the image.
pub fn unpack(image: &Path, dir: &Path) -> Result<PathBuf> {
    let name = image.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
    let m = COMPRESSED.captures(&name).ok_or_else(|| anyhow!("not a compressed image (.img.gz, .img.bz2 or .img.zst)"))?;
    let ext = m[2].to_lowercase();
    let out = dir.join(&name[..name.len() - ext.len() - 1]);
    if out.exists() {
        bail!("{} exists already", out.display());
    }
    if ext == "zst" {
        if !crate::diskcheck::on_path("zstd") {
            bail!("install the zstd program to unpack .zst images");
        }
        let (ok, msg) = combined("zstd", &["-d", "-q", "-o", &out.to_string_lossy(), &image.to_string_lossy()]);
        if !ok {
            bail!("zstd: {}", msg.trim());
        }
        return Ok(out);
    }
    let input = std::io::BufReader::new(
        std::fs::File::open(image).map_err(|e| anyhow!("open {}: {}", image.display(), crate::format::io_error(&e)))?,
    );
    let mut r: Box<dyn std::io::Read> =
        if ext == "gz" { Box::new(flate2::read::MultiGzDecoder::new(input)) } else { Box::new(bzip2::read::MultiBzDecoder::new(input)) };
    let part = PathBuf::from(format!("{}.part", out.display()));
    let mut f = std::fs::OpenOptions::new().write(true).create_new(true).open(&part)?;
    if let Err(e) = std::io::copy(&mut r, &mut f) {
        let _ = std::fs::remove_file(&part);
        return Err(e.into());
    }
    f.sync_all()?;
    std::fs::rename(&part, &out)?;
    Ok(out)
}

static RE_LOOP: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"as (/dev/loop\d+)").unwrap());
static RE_MOUNTED: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"at (/\S.*?)\.?\s*$").unwrap());

fn partitions(dev: &str) -> Vec<String> {
    let (dir, base) = dev.rsplit_once('/').unwrap_or(("/dev", dev));
    let mut v: Vec<String> = std::fs::read_dir(dir)
        .map(|rd| {
            rd.flatten()
                .map(|e| e.file_name().to_string_lossy().into_owned())
                .filter(|n| n.starts_with(&format!("{base}p")))
                .map(|n| format!("{dir}/{n}"))
                .collect()
        })
        .unwrap_or_default();
    v.sort();
    if v.is_empty() {
        v.push(dev.into()); // a partition image, or a disk without a partition table
    }
    v
}

#[cfg(unix)]
fn is_root() -> bool {
    unsafe { libc::geteuid() == 0 }
}
#[cfg(not(unix))]
fn is_root() -> bool {
    false
}

/// Opens an image read-only and mounts its partitions.
pub fn mount_image(image: &Path) -> Result<Mounted> {
    let abs = std::path::absolute(image)?;
    let st = std::fs::metadata(&abs)?;
    if st.is_dir() {
        if is_clonezilla(&abs) {
            bail!(CLONEZILLA_HELP);
        }
        bail!("that is a folder, not a disk image");
    }
    let abs_s = abs.to_string_lossy().into_owned();
    if COMPRESSED.is_match(&abs_s) {
        bail!("this image is compressed: unpack it first (drive-atlas image unpack)");
    }
    let mut m = Mounted { image: abs.clone(), ..Default::default() };
    if cfg!(target_os = "linux") {
        if is_root() {
            return mount_as_root(m);
        }
        if !crate::diskcheck::on_path("udisksctl") {
            bail!("udisksctl (udisks2) is needed; or as root: losetup -fP --show -r {abs_s} and mount the partitions read-only");
        }
        let (ok, out) = combined("udisksctl", &["loop-setup", "--read-only", "-f", &abs_s]);
        let Some(lm) = RE_LOOP.captures(&out).filter(|_| ok) else {
            if out.contains("NotAuthorized") {
                bail!("the system didn't allow opening the image: this works from a desktop session (it may ask for your password); over SSH use  sudo losetup -fP --show -r {abs_s}  and mount the partitions read-only, or double-click the image in your file manager (GNOME Disks / KDE Partition Manager)");
            }
            bail!("couldn't open the image: {}", out.trim());
        };
        m.device = lm[1].to_string();
        for p in partitions(&m.device) {
            let (ok, out) = combined("udisksctl", &["mount", "-o", "ro", "-b", &p]);
            if let Some(mm) = RE_MOUNTED.captures(out.trim()).filter(|_| ok) {
                m.volumes.push(mm[1].to_string());
            }
        }
    } else if cfg!(target_os = "macos") {
        let (ok, out) = combined("hdiutil", &["attach", "-readonly", "-imagekey", "diskimage-class=CRawDiskImage", &abs_s]);
        if !ok {
            bail!("couldn't open the image: {}", out.trim());
        }
        for line in out.lines() {
            let f: Vec<&str> = line.split('\t').collect();
            let dev = f[0].trim();
            if m.device.is_empty() && dev.starts_with("/dev/disk") {
                m.device = dev.into();
            }
            if f.len() >= 3 && f[f.len() - 1].trim().starts_with('/') {
                m.volumes.push(f[f.len() - 1].trim().into());
            }
        }
    } else if cfg!(windows) {
        let ext = abs.extension().map(|e| e.to_string_lossy().to_lowercase()).unwrap_or_default();
        if !matches!(ext.as_str(), "vhd" | "vhdx" | "iso") {
            bail!("Windows can't open raw .img/.dd images by itself: use OSFMount (free, read-only) to mount it, or 7-Zip to take files out of it; then add the drive letter in Drive Atlas");
        }
        let ps = format!(
            "$d = Mount-DiskImage -ImagePath '{}' -Access ReadOnly -PassThru; ($d | Get-Disk | Get-Partition | Get-Volume).DriveLetter",
            abs_s.replace('\'', "''")
        );
        let (ok, out) = combined("powershell", &["-NoProfile", "-Command", &ps]);
        if !ok {
            bail!("couldn't open the image: {}", out.trim());
        }
        m.device = abs_s.clone();
        m.volumes.extend(out.split_whitespace().filter(|l| l.len() == 1).map(|l| format!("{l}:\\")));
    } else {
        bail!("opening disk images isn't supported on this system");
    }
    if m.volumes.is_empty() {
        bail!("the image opened, but no partition could be mounted (unknown file system, or encrypted – BitLocker/LUKS/FileVault)");
    }
    Ok(m)
}

fn mount_as_root(mut m: Mounted) -> Result<Mounted> {
    let (ok, out) = combined("losetup", &["-f", "-P", "-r", "--show", &m.image.to_string_lossy()]);
    if !ok {
        bail!("losetup: {}", out.trim());
    }
    m.device = out.trim().to_string();
    let _ = combined("udevadm", &["settle"]);
    for p in partitions(&m.device) {
        let dir = format!("/mnt/drive-atlas-{}", p.rsplit('/').next().unwrap_or(&p));
        if std::fs::create_dir_all(&dir).is_err() {
            continue;
        }
        if combined("mount", &["-o", "ro", &p, &dir]).0 {
            m.volumes.push(dir);
        } else {
            let _ = std::fs::remove_dir(&dir);
        }
    }
    if m.volumes.is_empty() {
        let _ = combined("losetup", &["-d", &m.device]);
        bail!("the image opened, but no partition could be mounted (unknown file system, or encrypted)");
    }
    Ok(m)
}

pub fn unmount_image(m: &Mounted) -> Result<()> {
    if cfg!(target_os = "linux") {
        for v in &m.volumes {
            let _ = combined("umount", &[v]);
        }
        if is_root() {
            for v in &m.volumes {
                let _ = std::fs::remove_dir(v); // the mount points made by mount_as_root
            }
            let (ok, out) = combined("losetup", &["-d", &m.device]);
            if !ok {
                bail!("{}", out.trim());
            }
            return Ok(());
        }
        let mut parts = partitions(&m.device);
        parts.push(m.device.clone());
        for p in parts {
            let _ = combined("udisksctl", &["unmount", "--no-user-interaction", "-b", &p]);
        }
        let (ok, out) = combined("udisksctl", &["loop-delete", "--no-user-interaction", "-b", &m.device]);
        if !ok {
            bail!("{}", out.trim());
        }
    } else if cfg!(target_os = "macos") {
        let (ok, out) = combined("hdiutil", &["detach", &m.device]);
        if !ok {
            bail!("{}", out.trim());
        }
    } else if cfg!(windows) {
        let ps = format!("Dismount-DiskImage -ImagePath '{}'", m.image.to_string_lossy().replace('\'', "''"));
        let (ok, out) = combined("powershell", &["-NoProfile", "-Command", &ps]);
        if !ok {
            bail!("{}", out.trim());
        }
    }
    Ok(())
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct OldHome {
    pub path: PathBuf,
    pub user: String,
    /// windows, darwin, linux.
    pub os: String,
}

/// The users' home folders on an old system disk.
pub fn find_homes(volume: &Path) -> Vec<OldHome> {
    const SKIP: &[&str] = &["Public", "Default", "Default User", "All Users", "Shared", "Guest", "lost+found", "desktop.ini"];
    let mut out = Vec::new();
    let mut add = |dir: PathBuf, os: &str| {
        let Ok(rd) = std::fs::read_dir(&dir) else { return };
        let mut ents: Vec<_> = rd.flatten().collect();
        ents.sort_by_key(|e| e.file_name());
        for e in ents {
            let n = e.file_name().to_string_lossy().into_owned();
            if !e.path().is_dir() || SKIP.contains(&n.as_str()) || n.starts_with('.') {
                continue;
            }
            out.push(OldHome { path: e.path(), user: n, os: os.into() });
        }
    };
    let ex = |p: &str| volume.join(p).exists();
    if ex("Windows/System32") {
        add(volume.join("Users"), "windows");
    } else if ex("System/Library") || (ex("Users") && !ex("home")) {
        add(volume.join("Users"), "darwin");
    }
    if ex("home") && (ex("etc") || ex("usr")) {
        add(volume.join("home"), "linux");
    }
    if ex("@home") {
        add(volume.join("@home"), "linux"); // btrfs root of an openSUSE/Ubuntu install
    }
    out
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct ImportResult {
    pub copied: usize,
    pub present: usize,
    /// A different file with the same name was there; left alone.
    pub kept: usize,
    /// Bytes of caches left out.
    pub skipped: i64,
    pub failed: usize,
    pub bytes: i64,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub errors: Vec<String>,
}

fn rebuild(rel: &str) -> bool {
    super::reinstall::rebuild_pub(rel)
}

fn selected(rel: &str, only: &[String]) -> bool {
    only.is_empty()
        || only.iter().any(|o| {
            let o = o.trim_matches('/');
            o.is_empty() || rel == o || rel.starts_with(&format!("{o}/"))
        })
}

/// Copies an old home folder into the new one: only what is missing, caches left out, every file checked.
pub fn import_home(src: &Path, dst: &Path, only: &[String], dry: bool, mut progress: Progress) -> Result<ImportResult> {
    let mut res = ImportResult::default();
    if inside(dst, src) || inside(src, dst) {
        bail!("the old and the new home folder must not be inside each other");
    }
    let mut files = Vec::new();
    let mut stack = vec![src.to_path_buf()];
    while let Some(d) = stack.pop() {
        let rd = match std::fs::read_dir(&d) {
            Ok(rd) => rd,
            Err(e) => {
                res.failed += 1;
                if res.errors.len() < 50 {
                    res.errors.push(format!("{}: {e}", d.display()));
                }
                continue;
            }
        };
        for e in rd.flatten() {
            let p = e.path();
            let rel = p.strip_prefix(src).unwrap_or(&p).to_string_lossy().replace('\\', "/");
            let Ok(ft) = e.file_type() else { continue };
            if ft.is_dir() {
                let probe = format!("{rel}/x");
                if rebuild(&probe) && !in_location(&probe, "") {
                    res.skipped += crate::apps::dir_size(&p);
                } else {
                    stack.push(p);
                }
                continue;
            }
            if !ft.is_file() || !selected(&rel, only) {
                continue;
            }
            if (rebuild(&rel) && !in_location(&rel, "")) || cache_name(&rel) {
                res.skipped += e.metadata().map(|m| m.len() as i64).unwrap_or(0);
                continue;
            }
            files.push(rel);
        }
    }
    files.sort();
    for (i, rel) in files.iter().enumerate() {
        let (s, t) = (src.join(rel), dst.join(rel));
        let Ok(m) = std::fs::metadata(&s) else {
            res.failed += 1;
            continue;
        };
        if dry {
            if t.exists() {
                res.present += 1;
            } else {
                res.copied += 1;
                res.bytes += m.len() as i64;
            }
            continue;
        }
        match hash_file(&s).and_then(|sum| copy_verified(&s, &t, &sum)) {
            Err(e) if e.to_string().contains("different file") => res.kept += 1,
            Err(e) => {
                res.failed += 1;
                if res.errors.len() < 50 {
                    res.errors.push(format!("{rel}: {e}"));
                }
            }
            Ok(st) if st == "already there" => res.present += 1,
            Ok(_) => {
                res.copied += 1;
                res.bytes += m.len() as i64;
            }
        }
        if let Some(p) = progress.as_mut() {
            p(i + 1, files.len(), rel);
        }
    }
    Ok(res)
}
