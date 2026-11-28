//! macOS: getfsstat and `diskutil info -plist`.

use std::collections::HashMap;
use std::ffi::CStr;
use std::path::Path;
use std::process::Command;
use std::sync::Mutex;

use anyhow::{bail, Result};

use super::Volume;

pub const CASE_INSENSITIVE: bool = true;

#[derive(Default, Clone)]
struct DiskInfo {
    uuid: String,
    name: String,
    media: String,
    removable: bool,
    internal: bool,
}

static CACHE: Mutex<Option<HashMap<String, DiskInfo>>> = Mutex::new(None);

/// Volume UUID and media details from diskutil (cached per device).
fn diskutil_info(device: &str, mount: &str) -> DiskInfo {
    let key = format!("{device}|{mount}");
    if let Some(d) = CACHE
        .lock()
        .unwrap()
        .get_or_insert_with(HashMap::new)
        .get(&key)
    {
        return d.clone();
    }
    let mut di = DiskInfo::default();
    if let Ok(out) = Command::new("diskutil")
        .args(["info", "-plist", mount])
        .output()
    {
        let text = String::from_utf8_lossy(&out.stdout);
        let mut key: Option<String> = None;
        for raw in text.lines() {
            let l = raw.trim();
            if let Some(k) = l
                .strip_prefix("<key>")
                .and_then(|r| r.strip_suffix("</key>"))
            {
                key = Some(k.to_string());
                continue;
            }
            let Some(k) = key.take() else { continue };
            let val = l
                .strip_prefix("<string>")
                .and_then(|r| r.strip_suffix("</string>"))
                .unwrap_or("");
            let is_true = l == "<true/>";
            match k.as_str() {
                "VolumeUUID" => di.uuid = val.into(),
                "VolumeName" => di.name = val.into(),
                "MediaName" | "IORegistryEntryName" if di.media.is_empty() => di.media = val.into(),
                "RemovableMediaOrExternalDevice" | "Ejectable" if is_true => di.removable = true,
                "Internal" => di.internal = is_true,
                _ => {}
            }
        }
    }
    CACHE
        .lock()
        .unwrap()
        .get_or_insert_with(HashMap::new)
        .insert(key, di.clone());
    di
}

pub fn list_volumes() -> Result<Vec<Volume>> {
    let n = unsafe { libc::getfsstat(std::ptr::null_mut(), 0, libc::MNT_NOWAIT) };
    if n < 0 {
        bail!("getfsstat failed");
    }
    let mut buf: Vec<libc::statfs> = vec![unsafe { std::mem::zeroed() }; n as usize + 8];
    let size = (buf.len() * std::mem::size_of::<libc::statfs>()) as libc::c_int;
    let n = unsafe { libc::getfsstat(buf.as_mut_ptr(), size, libc::MNT_NOWAIT) };
    if n < 0 {
        bail!("getfsstat failed");
    }
    let mut out = Vec::new();
    for st in &buf[..n as usize] {
        let s = |a: &[libc::c_char]| {
            unsafe { CStr::from_ptr(a.as_ptr()) }
                .to_string_lossy()
                .into_owned()
        };
        let (fstype, mp, from) = (
            s(&st.f_fstypename),
            s(&st.f_mntonname),
            s(&st.f_mntfromname),
        );
        if fstype == "devfs" || fstype == "autofs" || fstype == "nullfs" {
            continue;
        }
        if mp.starts_with("/System/Volumes/")
            || mp.starts_with("/private/var/")
            || mp.starts_with("/Library/Developer/CoreSimulator")
        {
            continue;
        }
        let local = st.f_flags & (libc::MNT_LOCAL as u32) != 0;
        if !local && !fstype.starts_with("smb") && !fstype.starts_with("nfs") && fstype != "afpfs" {
            continue;
        }
        let mut v = Volume {
            mount_point: mp.clone(),
            device: from.trim_start_matches("/dev/").to_string(),
            fs_type: fstype,
            capacity: st.f_blocks * st.f_bsize as u64,
            free: st.f_bavail * st.f_bsize as u64,
            system: st.f_flags & (libc::MNT_ROOTFS as u32) != 0 || mp == "/",
            ..Default::default()
        };
        if v.capacity == 0 {
            continue;
        }
        let di = diskutil_info(&v.device, &mp);
        v.uuid = di.uuid;
        v.label = di.name;
        if v.label.is_empty() && mp != "/" {
            v.label = mp.rsplit('/').next().unwrap_or("").to_string();
        }
        v.hardware_id = di.media;
        v.removable = di.removable || (!di.internal && mp.starts_with("/Volumes/"));
        out.push(v);
    }
    Ok(out)
}

pub fn hide_file(p: &Path) {
    let _ = Command::new("chflags").arg("hidden").arg(p).status();
}

pub fn hostname() -> String {
    let mut buf = [0u8; 256];
    if unsafe { libc::gethostname(buf.as_mut_ptr() as *mut libc::c_char, buf.len()) } != 0 {
        return String::new();
    }
    let n = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    String::from_utf8_lossy(&buf[..n])
        .trim_end_matches(".local")
        .to_string()
}
