//! Drive health: the disk's own SMART report, read-only mounts, the USB
//! link, errors in the system log, free space, a small write test, a sample
//! of catalogued files checked against the catalog, speed tests – and a
//! history per drive (health/<id>.jsonl, the same as the Go version).
//! Helper programs run without console windows on Windows.

mod smart;
mod speed;
mod sys;

use std::io::{BufRead, Write};
use std::path::PathBuf;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use anyhow::Result;
use rand::seq::SliceRandom;
use serde::{Deserialize, Serialize};

pub use smart::{parse_diskutil, parse_smartctl, parse_udisks, parse_windows_disk, read_smart, smartctl_installed};
pub use speed::{judge, speed_test, SPEED_FILE};
pub use sys::{kernel_error_item, read_only_from_mounts, usb_item};

use crate::catalog::{Drive, Store};
use crate::drives::Volume;
use crate::format;
use crate::gotime::GoTime;
use crate::hash;

pub const OK: &str = "ok";
pub const INFO: &str = "info";
pub const WARN: &str = "warn";
pub const BAD: &str = "bad";
/// Could not be checked.
pub const SKIP: &str = "skip";

fn rank(l: &str) -> u8 {
    match l {
        OK => 1,
        INFO => 2,
        WARN => 3,
        BAD => 4,
        _ => 0,
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct Item {
    pub id: String,
    pub name: String,
    pub level: String,
    pub text: String,
}

pub(crate) fn item(id: &str, name: &str, level: &str, text: impl Into<String>) -> Item {
    Item { id: id.into(), name: name.into(), level: level.into(), text: text.into() }
}

fn zero_i64(n: &i64) -> bool {
    *n == 0
}
fn zero_i32(n: &i32) -> bool {
    *n == 0
}
fn zero_f(n: &f64) -> bool {
    *n == 0.0
}
fn zero_u64(n: &u64) -> bool {
    *n == 0
}

/// The disk's own health report.
#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct Smart {
    /// smartctl, udisks, windows, diskutil.
    pub source: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub serial: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub firmware: String,
    /// ATA, NVMe, SCSI, USB.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub protocol: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub ssd: Option<bool>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub passed: Option<bool>,
    #[serde(rename = "tempC", default, skip_serializing_if = "zero_i32")]
    pub temp_c: i32,
    #[serde(rename = "powerOnHours", default, skip_serializing_if = "zero_i64")]
    pub power_on_hours: i64,
    #[serde(rename = "powerCycles", default, skip_serializing_if = "zero_i64")]
    pub power_cycles: i64,
    /// ATA 5.
    #[serde(default, skip_serializing_if = "zero_i64")]
    pub reallocated: i64,
    /// ATA 197.
    #[serde(default, skip_serializing_if = "zero_i64")]
    pub pending: i64,
    /// ATA 198.
    #[serde(rename = "uncorrectable", default, skip_serializing_if = "zero_i64")]
    pub uncorrect: i64,
    /// ATA 199: cable or connector.
    #[serde(rename = "crcErrors", default, skip_serializing_if = "zero_i64")]
    pub crc_errors: i64,
    /// SSD life used, 0–100+.
    #[serde(rename = "wearPercent", default, skip_serializing_if = "zero_i32")]
    pub wear_percent: i32,
    /// NVMe available spare.
    #[serde(rename = "sparePercent", default, skip_serializing_if = "Option::is_none")]
    pub spare_percent: Option<i32>,
    #[serde(rename = "mediaErrors", default, skip_serializing_if = "zero_i64")]
    pub media_errors: i64,
    #[serde(rename = "unsafeShutdowns", default, skip_serializing_if = "zero_i64")]
    pub unsafe_off: i64,
    #[serde(rename = "writtenTB", default, skip_serializing_if = "zero_f")]
    pub written_tb: f64,
    /// Attributes at or past their threshold.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub failing: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub note: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct Speed {
    #[serde(rename = "sizeMB")]
    pub size_mb: u64,
    #[serde(rename = "writeMBs")]
    pub write_mbs: f64,
    #[serde(rename = "readMBs")]
    pub read_mbs: f64,
    /// 4 KB random reads per second.
    #[serde(rename = "randomIOPS", default, skip_serializing_if = "zero_f")]
    pub random_iops: f64,
    /// The system's cache was bypassed.
    pub direct: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub note: String,
}

/// One line of a drive's health history.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Record {
    #[serde(rename = "t")]
    pub time: GoTime,
    /// connect, disconnect, check, speed.
    pub event: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub host: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub mount: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub level: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub summary: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub items: Vec<Item>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub smart: Option<Smart>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub speed: Option<Speed>,
    #[serde(default, skip_serializing_if = "zero_u64")]
    pub free: u64,
    #[serde(default, skip_serializing_if = "zero_u64")]
    pub capacity: u64,
    /// Disconnect: how long it was connected.
    #[serde(rename = "minutes", default, skip_serializing_if = "zero_f")]
    pub duration: f64,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct Report {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub time: GoTime,
    pub level: String,
    pub summary: String,
    pub items: Vec<Item>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub smart: Option<Smart>,
}

#[derive(Default)]
pub struct Options {
    pub no_smart: bool,
    /// Skip the small write test.
    pub no_write: bool,
    /// Catalogued files to look for (default 200).
    pub samples: usize,
    /// Of those, files whose content is checked against the catalog (default 5).
    pub verify: usize,
    pub previous: Option<Vec<Record>>,
}

/// Runs the checks for a connected drive.
pub fn check(store: &Store, d: &Drive, v: &Volume, opt: Options) -> Report {
    let samples = if opt.samples == 0 { 200 } else { opt.samples };
    let verify = if opt.verify == 0 { 5 } else { opt.verify };
    let previous = opt.previous.unwrap_or_else(|| history(store, &d.id).unwrap_or_default());
    let mut r = Report { drive_id: d.id.clone(), label: d.label.clone(), time: GoTime::now(), ..Default::default() };
    if !opt.no_smart && d.folder.is_empty() {
        match read_smart(&v.device) {
            Ok(sm) => {
                r.items.extend(judge_smart(&sm, last_smart(&previous)));
                r.smart = Some(sm);
            }
            Err(e) => r.items.push(item("smart", "SMART health report", SKIP, e.to_string())),
        }
    }
    r.items.extend(sys::system_checks(v));
    if v.capacity > 0 {
        let used = v.capacity.saturating_sub(v.free) as f64 / v.capacity as f64;
        let mut text = format!("{} free of {} ({:.0}% used)", format::usize_fmt(v.free), format::usize_fmt(v.capacity), used * 100.0);
        let lvl = if used > 0.95 {
            text += " – a drive this full is slow and has no room left to copy";
            BAD
        } else if used > 0.9 {
            WARN
        } else {
            OK
        };
        r.items.push(item("space", "Free space", lvl, text));
        if d.capacity > 0 && !similar(d.capacity, v.capacity) {
            r.items.push(item(
                "capacity",
                "Size",
                WARN,
                format!(
                    "the drive reports {}, the catalog {} – is it the same drive or partition?",
                    format::usize_fmt(v.capacity),
                    format::usize_fmt(d.capacity)
                ),
            ));
        }
    }
    if let Some(it) = fs_advice(&v.fs_type) {
        r.items.push(it);
    }
    if !opt.no_write && d.folder.is_empty() {
        r.items.push(write_test(&PathBuf::from(&v.mount_point)));
    }
    if let Some(it) = sample_catalog(store, d, v, samples, verify) {
        r.items.push(it);
    }
    if let Some(it) = speed_trend(&previous) {
        r.items.push(it);
    }
    if let Some(t) = d.last_seen.0 {
        let months = (chrono::Local::now().signed_duration_since(t).num_seconds() as f64) / 3600.0 / 24.0 / 30.0;
        if months >= 12.0 {
            r.items.push(item(
                "seen",
                "Last connected",
                INFO,
                format!("{months:.0} months ago – good that it was plugged in; hard drives should spin up once a year"),
            ));
        }
    }
    (r.level, r.summary) = summarize(&r.items);
    r
}

fn summarize(items: &[Item]) -> (String, String) {
    let level = items.iter().map(|i| i.level.as_str()).fold(OK, |a, b| if rank(b) > rank(a) { b } else { a });
    if level == WARN || level == BAD {
        let worst: Vec<String> = items.iter().filter(|i| i.level == level).map(|i| format!("{}: {}", i.name, i.text)).collect();
        return (level.into(), worst.join(" · "));
    }
    let n = items.iter().filter(|i| i.level == OK || i.level == INFO).count();
    (level.into(), format!("all {n} checks passed"))
}

fn similar(a: u64, b: u64) -> bool {
    let (a, b) = if a > b { (b, a) } else { (a, b) };
    b == 0 || a as f64 / b as f64 > 0.98
}

fn last_smart(rs: &[Record]) -> Option<&Smart> {
    rs.iter().rev().find_map(|r| r.smart.as_ref())
}

fn judge_smart(s: &Smart, prev: Option<&Smart>) -> Vec<Item> {
    let mut out = Vec::new();
    let who = if s.model.is_empty() { "the disk" } else { &s.model };
    let name = "SMART health report";
    if s.passed == Some(false) {
        out.push(item("smart", name, BAD, format!("{who} reports it is FAILING – copy everything off it now")));
    } else if !s.failing.is_empty() {
        out.push(item("smart", name, BAD, format!("past the maker's limit: {} – copy everything off it now", s.failing.join(", "))));
    } else if s.passed.is_some() {
        out.push(item("smart", name, OK, format!("passed ({})", s.source)));
    } else {
        out.push(item("smart", name, INFO, format!("read ({}), no overall verdict given", s.source)));
    }
    let bad = s.reallocated + s.pending + s.uncorrect;
    if s.pending > 0 || s.uncorrect > 0 {
        out.push(item(
            "sectors",
            "Bad sectors",
            BAD,
            format!(
                "{} waiting to be replaced, {} unreadable, {} replaced – the disk is losing data: back it up now",
                s.pending, s.uncorrect, s.reallocated
            ),
        ));
    } else if s.reallocated > 0 {
        let (lvl, text) = match prev {
            Some(p) if s.reallocated > p.reallocated => (
                BAD,
                format!(
                    "{} replaced, {} more since last time – it is getting worse: back it up and replace it",
                    s.reallocated,
                    s.reallocated - p.reallocated
                ),
            ),
            _ => (WARN, format!("{} replaced by spares – keep an eye on it", s.reallocated)),
        };
        out.push(item("sectors", "Bad sectors", lvl, text));
    } else if bad == 0 && s.source != "windows" {
        out.push(item("sectors", "Bad sectors", OK, "none"));
    }
    if s.media_errors > 0 {
        out.push(item("media", "Media errors", WARN, format!("{} (NVMe) – back it up", s.media_errors)));
    }
    if s.crc_errors > 0 {
        let (lvl, text) = match prev {
            Some(p) if s.crc_errors > p.crc_errors => {
                (WARN, format!("{} new transfer errors since last time – try another cable or port", s.crc_errors - p.crc_errors))
            }
            _ => (INFO, format!("{} transfer errors so far – usually the cable or port, not the disk", s.crc_errors)),
        };
        out.push(item("crc", "Cable and connection", lvl, text));
    }
    if s.temp_c > 0 {
        let limit = if s.ssd == Some(true) { 70 } else { 55 };
        let mut text = format!("{} °C", s.temp_c);
        let lvl = if s.temp_c >= limit {
            text += " – hot: give it air, don't leave it in the sun or stacked";
            WARN
        } else {
            OK
        };
        out.push(item("temp", "Temperature", lvl, text));
    }
    if s.wear_percent > 0 || s.spare_percent.is_some() {
        let mut text = format!("{}% of its rated life used", s.wear_percent);
        let mut lvl = if s.wear_percent >= 90 {
            text += " – replace it soon";
            BAD
        } else if s.wear_percent >= 70 {
            WARN
        } else {
            OK
        };
        if let Some(sp) = s.spare_percent {
            text += &format!(", {sp}% spare left");
            if sp < 10 {
                lvl = BAD;
            }
        }
        if s.written_tb > 0.0 {
            text += &format!(", {:.1} TB written", s.written_tb);
        }
        out.push(item("wear", "SSD wear", lvl, text));
    }
    if s.power_on_hours > 0 {
        let years = s.power_on_hours as f64 / 24.0 / 365.0;
        let mut text = format!("{} hours running ({years:.1} years)", format::int(s.power_on_hours));
        if s.power_cycles > 0 {
            text += &format!(", switched on {} times", format::int(s.power_cycles));
        }
        let lvl = if years >= 5.0 && s.ssd != Some(true) {
            text += " – an old hard drive: keep a second copy of everything on it";
            WARN
        } else {
            INFO
        };
        out.push(item("age", "Age", lvl, text));
    }
    if let Some(p) = prev.filter(|p| s.unsafe_off > 0 && s.unsafe_off > p.unsafe_off) {
        out.push(item(
            "unsafe",
            "Unplugged without ejecting",
            INFO,
            format!("{} more times since last check – eject it first, so nothing is lost", s.unsafe_off - p.unsafe_off),
        ));
    }
    out
}

fn fs_advice(fs: &str) -> Option<Item> {
    match fs.to_lowercase().as_str() {
        "vfat" | "fat32" | "msdos" | "fat" => Some(item(
            "fs",
            "File system",
            INFO,
            "FAT32: files over 4 GB don't fit and it has no journal – exFAT, NTFS or APFS/ext4 are safer",
        )),
        "exfat" => Some(item("fs", "File system", INFO, "exFAT works everywhere but has no journal: always eject it before unplugging")),
        _ => None,
    }
}

fn short_err(e: &std::io::Error) -> String {
    let s = e.to_string();
    // "Permission denied (os error 13)" → "permission denied", like Go's messages.
    let s = s.split(" (os error").next().unwrap_or(&s).to_string();
    let mut c = s.chars();
    match c.next() {
        Some(f) => f.to_lowercase().collect::<String>() + c.as_str(),
        None => s,
    }
}

/// Writes 1 MB, syncs it, reads it back and compares.
fn write_test(root: &std::path::Path) -> Item {
    let p = root.join(".drive-atlas-writetest.tmp");
    let mut data = vec![0u8; 1 << 20];
    rand::Rng::fill(&mut rand::rng(), &mut data[..]);
    let start = Instant::now();
    let write = || -> std::io::Result<()> {
        let mut f = std::fs::File::create(&p)?;
        f.write_all(&data)?;
        f.sync_all()
    };
    if let Err(e) = write() {
        let _ = std::fs::remove_file(&p);
        return item(
            "write",
            "Write test",
            WARN,
            format!("can't write to it: {} – it may be read-only, locked, full or damaged", short_err(&e)),
        );
    }
    let back = std::fs::read(&p);
    let _ = std::fs::remove_file(&p);
    match back {
        Err(e) => item("write", "Write test", BAD, format!("wrote 1 MB but couldn't read it back: {}", short_err(&e))),
        Ok(b) if b != data => {
            item("write", "Write test", BAD, "the 1 MB written came back different – the drive or its cable is corrupting data")
        }
        Ok(_) => item("write", "Write test", OK, format!("1 MB written, read back and compared ({} ms)", start.elapsed().as_millis())),
    }
}

/// Looks for a random sample of catalogued files and checks a few byte by byte.
fn sample_catalog(store: &Store, d: &Drive, v: &Volume, n: usize, verify: usize) -> Option<Item> {
    let es = store.entries(&d.id).ok()?;
    let mut root = PathBuf::from(if d.folder.is_empty() { &v.mount_point } else { &d.folder });
    if !d.scan_root.is_empty() {
        root = root.join(&d.scan_root);
    }
    let mut files: Vec<_> = es.iter().filter(|e| !e.is_dir && e.size > 0).collect();
    if files.is_empty() {
        return None;
    }
    files.shuffle(&mut rand::rng());
    files.truncate(n);
    let (mut missing, mut changed, mut verified, mut damaged) = (0, 0, 0, 0);
    let mut damaged_names = Vec::new();
    let deadline = Instant::now() + Duration::from_secs(20);
    for e in &files {
        let p = root.join(&e.path);
        let Ok(m) = std::fs::metadata(&p) else {
            missing += 1;
            continue;
        };
        let mtime = m.modified().ok().and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok()).map(|d| d.as_secs() as i64).unwrap_or(0);
        if m.len() as i64 != e.size || mtime != e.mod_time {
            changed += 1;
            continue;
        }
        let small = e.size < 64 << 20;
        if verified < verify && Instant::now() < deadline && (!e.quick_hash.is_empty() || (!e.hash.is_empty() && small)) {
            let (got, want) = if !e.hash.is_empty() && small {
                (hash::full_hash(&p), &e.hash)
            } else {
                (hash::quick_hash(&p, e.size as u64), &e.quick_hash)
            };
            match got {
                Err(_) => {
                    damaged += 1;
                    damaged_names.push(format!("{} (unreadable)", e.path));
                }
                Ok(g) if g != *want => {
                    damaged += 1;
                    damaged_names.push(e.path.clone());
                }
                _ => {}
            }
            verified += 1;
        }
    }
    let mut text = format!("{} of {} sampled files found", files.len() - missing, files.len());
    if changed > 0 {
        text += &format!(", {changed} changed since the last sync");
    }
    if verified > 0 {
        text += &format!(", {verified} checked byte by byte");
    }
    let level = if damaged > 0 {
        text += &format!(
            " – {damaged} have the same size and date but different content: silent damage. Restore them from a backup: {}",
            damaged_names.join(", ")
        );
        BAD
    } else if missing * 10 > files.len() {
        text += " – many are missing: were they moved or deleted? Sync the drive to update the catalog";
        WARN
    } else if missing > 0 || changed > 0 {
        INFO
    } else {
        OK
    };
    Some(item("files", "Catalogued files", level, text))
}

fn speed_trend(rs: &[Record]) -> Option<Item> {
    let sp: Vec<&Speed> = rs.iter().filter_map(|r| r.speed.as_ref()).filter(|s| s.read_mbs > 0.0).collect();
    if sp.len() < 2 {
        return None;
    }
    let (first, last) = (sp[0], sp[sp.len() - 1]);
    Some(if last.read_mbs < first.read_mbs * 0.6 {
        item(
            "trend",
            "Speed over time",
            WARN,
            format!(
                "reads at {:.0} MB/s, was {:.0} MB/s at first – slower discs can mean wear or a slower port/cable",
                last.read_mbs, first.read_mbs
            ),
        )
    } else {
        item("trend", "Speed over time", OK, format!("{:.0} MB/s read, as before ({:.0} MB/s at first)", last.read_mbs, first.read_mbs))
    })
}

static HIST: Mutex<()> = Mutex::new(());

fn history_file(store: &Store, id: &str) -> PathBuf {
    store.home.join("health").join(format!("{id}.jsonl"))
}

/// Adds a record to a drive's history (kept below 4 MB).
pub fn append(store: &Store, id: &str, mut r: Record) -> Result<()> {
    let _g = HIST.lock().unwrap();
    if r.time.is_zero() {
        r.time = GoTime::now();
    }
    if r.host.is_empty() {
        r.host = crate::drives::hostname();
    }
    let p = history_file(store, id);
    std::fs::create_dir_all(p.parent().unwrap())?;
    let mut f = std::fs::OpenOptions::new().create(true).append(true).open(&p)?;
    serde_json::to_writer(&mut f, &r)?;
    f.write_all(b"\n")?;
    drop(f);
    if std::fs::metadata(&p).is_ok_and(|m| m.len() > 4 << 20) {
        if let Ok(s) = std::fs::read_to_string(&p) {
            let lines: Vec<&str> = s.trim_end().lines().collect();
            if lines.len() > 2000 {
                let _ = std::fs::write(&p, lines[lines.len() - 2000..].join("\n") + "\n");
            }
        }
    }
    Ok(())
}

/// A drive's history, oldest first.
pub fn history(store: &Store, id: &str) -> Result<Vec<Record>> {
    let _g = HIST.lock().unwrap();
    let f = match std::fs::File::open(history_file(store, id)) {
        Ok(f) => f,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(e.into()),
    };
    let mut out: Vec<Record> =
        std::io::BufReader::new(f).lines().map_while(std::result::Result::ok).filter_map(|l| serde_json::from_str(&l).ok()).collect();
    out.sort_by_key(|r| r.time);
    Ok(out)
}

/// The newest full check.
pub fn latest(rs: &[Record]) -> Option<&Record> {
    rs.iter().rev().find(|r| r.event == "check")
}

pub fn record_report(store: &Store, r: &Report, v: &Volume) -> Result<()> {
    append(
        store,
        &r.drive_id,
        Record {
            time: r.time,
            event: "check".into(),
            mount: v.mount_point.clone(),
            level: r.level.clone(),
            summary: r.summary.clone(),
            items: r.items.clone(),
            smart: r.smart.clone(),
            free: v.free,
            capacity: v.capacity,
            ..Default::default()
        },
    )
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct Stats {
    pub connections: usize,
    pub hours: f64,
    pub first: GoTime,
    pub checks: usize,
    #[serde(rename = "speedTests")]
    pub speed_tests: usize,
    pub hosts: Vec<String>,
}

pub fn summarize_history(rs: &[Record]) -> Stats {
    let mut s = Stats::default();
    for r in rs {
        if s.first.is_zero() || r.time < s.first {
            s.first = r.time;
        }
        match r.event.as_str() {
            "connect" => s.connections += 1,
            "disconnect" => s.hours += r.duration / 60.0,
            "check" => s.checks += 1,
            "speed" => s.speed_tests += 1,
            _ => {}
        }
        if !r.host.is_empty() && !s.hosts.contains(&r.host) {
            s.hosts.push(r.host.clone());
        }
    }
    s
}

/// Logs the connection and runs the quick checks (not for folders or system disks).
pub fn on_connect(store: &Store, d: &Drive, v: &Volume) -> Option<Report> {
    let _ = append(
        store,
        &d.id,
        Record { event: "connect".into(), mount: v.mount_point.clone(), free: v.free, capacity: v.capacity, ..Default::default() },
    );
    if !d.folder.is_empty() || d.role == "system" {
        return None;
    }
    let r = check(store, d, v, Options::default());
    let _ = record_report(store, &r, v);
    Some(r)
}

pub fn on_disconnect(store: &Store, id: &str, since: Option<GoTime>) {
    let mut rec = Record { event: "disconnect".into(), ..Default::default() };
    if let Some(t) = since.and_then(|t| t.0) {
        rec.duration = chrono::Local::now().signed_duration_since(t).num_seconds() as f64 / 60.0;
    }
    let _ = append(store, id, rec);
}

pub fn icon(level: &str) -> &'static str {
    match level {
        OK => "✓",
        INFO => "·",
        WARN => "!",
        BAD => "✗",
        SKIP => "–",
        _ => "",
    }
}

/// Runs a helper program (no console window on Windows) for at most `timeout`;
/// returns its output even when it exits with an error code (smartctl does).
pub fn run_helper(timeout: Duration, name: &str, args: &[&str]) -> Option<Vec<u8>> {
    use std::io::Read;
    let mut child = crate::hidecmd::command(name)
        .args(args)
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::null())
        .spawn()
        .ok()?;
    let mut out = child.stdout.take()?;
    let reader = std::thread::spawn(move || {
        let mut b = Vec::new();
        let _ = out.read_to_end(&mut b);
        b
    });
    let start = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) if start.elapsed() > timeout => {
                let _ = child.kill();
                let _ = child.wait();
                break;
            }
            Ok(None) => std::thread::sleep(Duration::from_millis(20)),
            Err(_) => break,
        }
    }
    let b = reader.join().ok()?;
    (!b.is_empty()).then_some(b)
}

pub fn on_path(name: &str) -> bool {
    let Some(paths) = std::env::var_os("PATH") else { return false };
    std::env::split_paths(&paths).any(|d| d.join(name).is_file() || (cfg!(windows) && d.join(format!("{name}.exe")).is_file()))
}

pub(crate) use run_helper as run;

#[cfg(test)]
mod tests;
