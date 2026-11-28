//! What the system knows about a drive: read-only mounts, the USB link
//! speed, disk errors in the kernel log (Linux), dirty flags (Windows).

use std::time::Duration;

#[allow(unused_imports)]
use super::{item, run, Item, INFO, OK, WARN};
use crate::drives::Volume;

pub(crate) fn system_checks(v: &Volume) -> Vec<Item> {
    #[allow(unused_mut)]
    let mut out = Vec::new();
    #[cfg(target_os = "linux")]
    {
        if let Ok(m) = std::fs::read_to_string("/proc/mounts") {
            out.extend(read_only_from_mounts(&m, &v.mount_point, &v.fs_type));
        }
        if v.device.is_empty() {
            return out;
        }
        let disk = super::smart::linux_disk(&v.device);
        let name = disk.rsplit('/').next().unwrap_or(&disk).to_string();
        // lsblk knows the parent of partitions such as nvme0n1p1 best.
        let name = run(Duration::from_secs(5), "lsblk", &["-ndo", "PKNAME", &v.device])
            .and_then(|o| String::from_utf8_lossy(&o).split_whitespace().next().map(String::from))
            .unwrap_or(name);
        out.extend(usb_link(&name));
        if let Some(log) = run(Duration::from_secs(15), "journalctl", &["-k", "-q", "--no-pager", "-o", "cat", "--since", "-7d"]) {
            out.push(kernel_error_item(&String::from_utf8_lossy(&log), &name));
        }
    }
    #[cfg(target_os = "macos")]
    {
        if let Some(b) = run(Duration::from_secs(10), "mount", &[]) {
            for l in String::from_utf8_lossy(&b).lines().filter(|l| l.contains(&format!(" on {} (", v.mount_point))) {
                out.push(if l.contains("read-only") && !l.contains("ntfs") {
                    item("mount", "Mounted", WARN, "read-only – run First Aid in Disk Utility")
                } else if l.contains("ntfs") {
                    item("mount", "Mounted", INFO, "NTFS: macOS can only read it, not write")
                } else {
                    item("mount", "Mounted", OK, "read and write")
                });
            }
        }
        if let Some(b) = run(Duration::from_secs(10), "diskutil", &["info", &v.mount_point]) {
            let s = String::from_utf8_lossy(&b);
            let get = |k: &str| {
                s.lines().find_map(|l| l.trim().split_once(':').filter(|(a, _)| a.trim() == k).map(|(_, b)| b.trim().to_string()))
            };
            if let Some(p) = get("Protocol").filter(|p| !p.is_empty()) {
                let kind = if get("Solid State").as_deref() == Some("No") { "spinning hard drive" } else { "SSD or flash" };
                out.push(item("link", "Connection", OK, format!("{kind} over {p}")));
            }
        }
    }
    #[cfg(windows)]
    {
        let letter = v.mount_point.trim_end_matches([':', '\\']);
        if letter.len() == 1 {
            if let Some(b) = run(Duration::from_secs(20), "chkntfs", &[&format!("{letter}:")]) {
                let s = String::from_utf8_lossy(&b).to_lowercase();
                if s.contains("is dirty") {
                    out.push(item(
                        "dirty",
                        "File system",
                        WARN,
                        format!("marked as damaged (dirty) – run  chkdsk {letter}: /f  as administrator before you rely on it"),
                    ));
                } else if s.contains("not dirty") {
                    out.push(item("dirty", "File system", OK, "clean"));
                }
            }
        }
    }
    let _ = (v, Duration::ZERO);
    out
}

/// The mount options of a mount point in /proc/mounts.
pub fn read_only_from_mounts(mounts: &str, mount_point: &str, fs_type: &str) -> Option<Item> {
    for l in mounts.lines() {
        let f: Vec<&str> = l.split_whitespace().collect();
        if f.len() < 4 || f[1].replace("\\040", " ") != mount_point {
            continue;
        }
        if f[3].split(',').any(|o| o == "ro") {
            let fix = if f[2].contains("ntfs") || fs_type.to_lowercase().contains("ntfs") {
                "it was not ejected on Windows, or has errors: on Windows run  chkdsk /f  on it"
            } else if f[2].contains("fat") {
                "check it with fsck.vfat / fsck.exfat, or on Windows with chkdsk"
            } else {
                "check it with fsck (or GNOME Disks → Repair)"
            };
            return Some(item("mount", "Mounted", WARN, format!("read-only – usually the system found errors on it; {fix}")));
        }
        return Some(item("mount", "Mounted", OK, format!("read and write ({})", f[2])));
    }
    None
}

#[cfg(target_os = "linux")]
fn usb_link(disk: &str) -> Option<Item> {
    let sys = std::fs::canonicalize(std::path::Path::new("/sys/block").join(disk)).ok()?;
    let kind = match std::fs::read_to_string(sys.join("queue/rotational")) {
        Ok(s) if s.trim() == "1" => "spinning hard drive",
        Ok(_) => "SSD or flash",
        Err(_) => "",
    };
    let mut dir = sys.as_path();
    loop {
        if dir.join("idVendor").exists() {
            let mbit: f64 = std::fs::read_to_string(dir.join("speed")).ok()?.trim().parse().unwrap_or(0.0);
            return Some(usb_item(mbit, kind));
        }
        match dir.parent() {
            Some(p) if p != Path::new("/") => dir = p,
            _ => break,
        }
    }
    (!kind.is_empty()).then(|| item("link", "Connection", OK, format!("{kind}, connected inside or over Thunderbolt/SATA/NVMe")))
}

#[cfg(target_os = "linux")]
use std::path::Path;

/// The USB link speed in words.
pub fn usb_item(mbit: f64, kind: &str) -> Item {
    let name = match mbit {
        m if m == 1.5 => "USB 1 (1.5 Mbit/s)".to_string(),
        m if m == 12.0 => "USB 1 (12 Mbit/s)".to_string(),
        m if m == 480.0 => "USB 2 (480 Mbit/s)".to_string(),
        m if m == 5000.0 => "USB 3 (5 Gbit/s)".to_string(),
        m if m == 10000.0 => "USB 3.1/3.2 (10 Gbit/s)".to_string(),
        m if m == 20000.0 => "USB 3.2 2×2 (20 Gbit/s)".to_string(),
        m if m == 40000.0 => "USB4 / Thunderbolt (40 Gbit/s)".to_string(),
        m => format!("USB at {m:.0} Mbit/s"),
    };
    let mut text = if kind.is_empty() { name } else { format!("{kind} over {name}") };
    let level = if mbit <= 480.0 {
        text += " – at most about 40 MB/s: a USB 3 port (often blue) and a USB 3 cable can be up to 10× faster";
        INFO
    } else {
        OK
    };
    item("link", "Connection", level, text)
}

/// Disk errors for a disk in a week of kernel log.
pub fn kernel_error_item(log: &str, disk: &str) -> Item {
    let (mut io_err, mut resets) = (0, 0);
    for l in log.lines().filter(|l| l.contains(disk)) {
        let low = l.to_lowercase();
        if ["i/o error", "medium error", "unrecovered read error", "failed command", "uncorrectable"].iter().any(|w| low.contains(w)) {
            io_err += 1;
        } else if low.contains("reset") && low.contains("usb") {
            resets += 1;
        }
    }
    if io_err > 0 {
        item(
            "kernel",
            "System error log",
            WARN,
            format!("{io_err} read/write errors for {disk} in the last 7 days – back it up and check the cable"),
        )
    } else if resets > 3 {
        item(
            "kernel",
            "System error log",
            INFO,
            format!("the USB connection was reset {resets} times this week – a loose cable, a weak port or not enough power"),
        )
    } else {
        item("kernel", "System error log", OK, "no disk errors logged in the last 7 days")
    }
}
