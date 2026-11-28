//! Linux: /proc/self/mountinfo, /dev/disk/by-*, statvfs.

use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::Path;

use anyhow::Result;

use super::Volume;

pub const CASE_INSENSITIVE: bool = false;

/// Real (block-device backed or network) file systems worth showing.
const REAL_FS: &[&str] = &[
    "ext2", "ext3", "ext4", "xfs", "btrfs", "vfat", "fat", "msdos", "exfat", "ntfs", "ntfs3",
    "fuseblk", "hfs", "hfsplus", "apfs", "f2fs", "zfs", "jfs", "reiserfs", "udf", "iso9660", "nfs",
    "nfs4", "cifs", "smb3", "bcachefs",
];

/// Mount points that belong to the system, never to user drives.
const SKIP: &[&str] = &[
    "/proc",
    "/sys",
    "/dev",
    "/run/user",
    "/snap",
    "/boot",
    "/efi",
    "/recovery",
    "/usr",
    "/var",
    "/tmp",
    "/opt",
    "/etc",
    "/root",
    "/lib",
    "/bin",
    "/sbin",
    "/nix",
];

pub fn list_volumes() -> Result<Vec<Volume>> {
    let text = fs::read_to_string("/proc/self/mountinfo")?;
    let by_uuid = link_map("/dev/disk/by-uuid");
    let by_label = link_map("/dev/disk/by-label");
    let by_id = link_map("/dev/disk/by-id");
    let mut seen = HashSet::new();
    let mut out = Vec::new();
    for line in text.lines() {
        // 36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue
        let Some(sep) = line.find(" - ") else {
            continue;
        };
        let left: Vec<&str> = line[..sep].split_whitespace().collect();
        let right: Vec<&str> = line[sep + 3..].split_whitespace().collect();
        if left.len() < 5 || right.len() < 2 {
            continue;
        }
        let (root, mp, fstype, source) = (
            unescape_mount(left[3]),
            unescape_mount(left[4]),
            right[0],
            unescape_mount(right[1]),
        );
        if !REAL_FS.contains(&fstype) {
            continue;
        }
        // A bind mount of a sub-folder – except btrfs/bcachefs subvolumes and "/".
        if root != "/" && !(fstype == "btrfs" || fstype == "bcachefs" || mp == "/") {
            continue;
        }
        if SKIP
            .iter()
            .any(|p| mp == *p || mp.starts_with(&format!("{p}/")))
        {
            continue;
        }
        let dev = fs::canonicalize(&source)
            .map(|p| p.to_string_lossy().into_owned())
            .unwrap_or(source.clone());
        if dev.starts_with("/dev/") && !seen.insert(dev.clone()) {
            continue; // the same device mounted twice: keep the first
        }
        let mut v = Volume {
            mount_point: mp.clone(),
            device: dev.clone(),
            fs_type: fstype.into(),
            system: mp == "/",
            ..Default::default()
        };
        v.uuid = by_uuid.get(&dev).cloned().unwrap_or_default();
        v.label = by_label.get(&dev).cloned().unwrap_or_default();
        v.hardware_id = hardware_id(&by_id, &dev);
        v.removable = is_removable(&dev);
        if let Some((cap, free)) = statvfs(&mp) {
            v.capacity = cap;
            v.free = free;
        }
        if v.capacity == 0 && !fstype.starts_with("nfs") && fstype != "cifs" && fstype != "smb3" {
            continue;
        }
        out.push(v);
    }
    Ok(out)
}

fn statvfs(mp: &str) -> Option<(u64, u64)> {
    let c = std::ffi::CString::new(mp).ok()?;
    let mut st: libc::statvfs = unsafe { std::mem::zeroed() };
    if unsafe { libc::statvfs(c.as_ptr(), &mut st) } != 0 {
        return None;
    }
    let f = st.f_frsize as u64;
    Some((st.f_blocks as u64 * f, st.f_bavail as u64 * f))
}

/// Resolved device → the (longest) name of the links pointing at it.
fn link_map(dir: &str) -> HashMap<String, String> {
    let mut m: HashMap<String, String> = HashMap::new();
    let Ok(rd) = fs::read_dir(dir) else { return m };
    for e in rd.flatten() {
        let Ok(r) = fs::canonicalize(e.path()) else {
            continue;
        };
        let name = unescape_udev(&e.file_name().to_string_lossy());
        let r = r.to_string_lossy().into_owned();
        if m.get(&r).is_some_and(|old| old.len() >= name.len()) {
            continue;
        }
        m.insert(r, name);
    }
    m
}

/// A stable "bus-model_serial" for the disk a partition belongs to.
fn hardware_id(by_id: &HashMap<String, String>, dev: &str) -> String {
    let Some(id) = by_id.get(dev) else {
        return String::new();
    };
    let id = match id.rfind("-part") {
        Some(i) if i > 0 => &id[..i],
        _ => id,
    };
    if id.starts_with("wwn-") || id.starts_with("dm-") || id.starts_with("lvm-") {
        return String::new();
    }
    id.to_string()
}

fn is_removable(dev: &str) -> bool {
    let name = Path::new(dev)
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .unwrap_or_default();
    let Ok(real) = fs::canonicalize(Path::new("/sys/class/block").join(name)) else {
        return false;
    };
    for p in [real.as_path(), real.parent().unwrap_or(&real)] {
        if fs::read_to_string(p.join("removable")).is_ok_and(|s| s.trim() == "1") {
            return true;
        }
    }
    // USB hard drives usually say removable=0; look at the bus instead.
    real.to_string_lossy().contains("/usb")
}

/// \040 → space, as in /proc mount tables.
pub fn unescape_mount(s: &str) -> String {
    let b = s.as_bytes();
    let mut out = Vec::with_capacity(b.len());
    let mut i = 0;
    while i < b.len() {
        if b[i] == b'\\' && i + 3 < b.len() {
            if let Ok(n) = u8::from_str_radix(&s[i + 1..i + 4], 8) {
                out.push(n);
                i += 4;
                continue;
            }
        }
        out.push(b[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

/// \x20 → space, as udev writes link names.
fn unescape_udev(s: &str) -> String {
    let b = s.as_bytes();
    let mut out = Vec::with_capacity(b.len());
    let mut i = 0;
    while i < b.len() {
        if b[i] == b'\\' && i + 3 < b.len() && b[i + 1] == b'x' {
            if let Ok(n) = u8::from_str_radix(&s[i + 2..i + 4], 16) {
                out.push(n);
                i += 4;
                continue;
            }
        }
        out.push(b[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

pub fn hide_file(_: &Path) {}

pub fn hostname() -> String {
    let mut buf = [0u8; 256];
    if unsafe { libc::gethostname(buf.as_mut_ptr() as *mut libc::c_char, buf.len()) } != 0 {
        return String::new();
    }
    let n = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    String::from_utf8_lossy(&buf[..n]).into_owned()
}

#[cfg(test)]
mod tests {
    #[test]
    fn unescape() {
        assert_eq!(
            super::unescape_mount(r"/media/x/My\040Drive"),
            "/media/x/My Drive"
        );
        assert_eq!(super::unescape_udev(r"My\x20Drive"), "My Drive");
        assert!(!super::list_volumes().unwrap().is_empty());
    }
}
