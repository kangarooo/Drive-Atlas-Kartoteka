//! Windows: drive letters, volume names, serial numbers and free space.

use std::os::windows::ffi::OsStrExt;
use std::path::Path;

use anyhow::{bail, Result};
use windows_sys::Win32::Storage::FileSystem::{
    GetDiskFreeSpaceExW, GetDriveTypeW, GetLogicalDrives, GetVolumeInformationW,
    SetFileAttributesW, FILE_ATTRIBUTE_HIDDEN,
};
use windows_sys::Win32::System::Diagnostics::Debug::{SetErrorMode, SEM_FAILCRITICALERRORS};

use super::Volume;

pub const CASE_INSENSITIVE: bool = true;

const DRIVE_REMOVABLE: u32 = 2;
const DRIVE_FIXED: u32 = 3;
const DRIVE_REMOTE: u32 = 4;
const DRIVE_CDROM: u32 = 5;
const DRIVE_RAMDISK: u32 = 6;

fn wide(s: &str) -> Vec<u16> {
    std::ffi::OsStr::new(s)
        .encode_wide()
        .chain(Some(0))
        .collect()
}

fn from_wide(b: &[u16]) -> String {
    let n = b.iter().position(|&c| c == 0).unwrap_or(b.len());
    String::from_utf16_lossy(&b[..n])
}

pub fn list_volumes() -> Result<Vec<Volume>> {
    unsafe { SetErrorMode(SEM_FAILCRITICALERRORS) }; // no "insert a disk" dialogs for empty card readers
    let mask = unsafe { GetLogicalDrives() };
    if mask == 0 {
        bail!("GetLogicalDrives failed");
    }
    let sys_drive = std::env::var("SystemDrive")
        .unwrap_or_default()
        .trim_end_matches('\\')
        .to_uppercase();
    let mut out = Vec::new();
    for i in 0..26u32 {
        if mask & (1 << i) == 0 {
            continue;
        }
        let letter = char::from(b'A' + i as u8);
        let root = format!("{letter}:\\");
        let rootw = wide(&root);
        let dt = unsafe { GetDriveTypeW(rootw.as_ptr()) };
        if !matches!(
            dt,
            DRIVE_REMOVABLE | DRIVE_FIXED | DRIVE_REMOTE | DRIVE_CDROM | DRIVE_RAMDISK
        ) {
            continue;
        }
        let mut name = [0u16; 261];
        let mut fsname = [0u16; 261];
        let (mut serial, mut max_comp, mut flags) = (0u32, 0u32, 0u32);
        let ok = unsafe {
            GetVolumeInformationW(
                rootw.as_ptr(),
                name.as_mut_ptr(),
                name.len() as u32,
                &mut serial,
                &mut max_comp,
                &mut flags,
                fsname.as_mut_ptr(),
                fsname.len() as u32,
            )
        };
        if ok == 0 {
            continue; // no media (empty card reader or DVD drive)
        }
        let (mut avail, mut total, mut total_free) = (0u64, 0u64, 0u64);
        unsafe { GetDiskFreeSpaceExW(rootw.as_ptr(), &mut avail, &mut total, &mut total_free) };
        out.push(Volume {
            mount_point: root,
            device: format!("{letter}:"),
            label: from_wide(&name),
            fs_type: from_wide(&fsname).to_lowercase(),
            uuid: format!("{:04X}-{:04X}", serial >> 16, serial & 0xffff),
            capacity: total,
            free: avail,
            removable: dt == DRIVE_REMOVABLE,
            system: format!("{letter}:") == sys_drive,
            ..Default::default()
        });
    }
    Ok(out)
}

pub fn hide_file(p: &Path) {
    let w = wide(&p.to_string_lossy());
    unsafe { SetFileAttributesW(w.as_ptr(), FILE_ATTRIBUTE_HIDDEN) };
}

pub fn hostname() -> String {
    std::env::var("COMPUTERNAME").unwrap_or_default()
}
