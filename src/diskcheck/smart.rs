//! Reading the disk's own health report: smartctl when installed (also
//! through common USB bridges), otherwise what the system offers – UDisks on
//! Linux, Storage Spaces counters on Windows, diskutil on macOS.

use std::collections::HashMap;
use std::time::Duration;

use anyhow::{anyhow, bail, Result};
use serde::Deserialize;

use super::{on_path, run, Smart};

pub(crate) const NO_SMART: &str = "no SMART report";

pub fn smartctl_installed() -> bool {
    on_path("smartctl")
}

pub fn read_smart(device: &str) -> Result<Smart> {
    if device.is_empty() {
        bail!("the system gives no device for this drive");
    }
    let disk = whole_disk(device);
    let mut why = String::new();
    if smartctl_installed() {
        for typ in ["", "sat", "sntasmedia", "sntjmicron", "sntrealtek"] {
            let mut args = vec!["-a", "-j"];
            if !typ.is_empty() {
                args.extend(["-d", typ]);
            }
            args.push(&disk);
            let out = run(Duration::from_secs(30), "smartctl", &args).unwrap_or_default();
            let (s, msg) = parse_smartctl(&out);
            if let Some(s) = s {
                return Ok(s);
            }
            why = msg;
            let low = why.to_lowercase();
            if !low.contains("usb bridge") && !low.contains("device type") && !low.contains("not support") {
                break;
            }
        }
    }
    if let Some(s) = system_smart(device, &disk) {
        return Ok(s);
    }
    if why.to_lowercase().contains("permission") {
        bail!("smartctl needs administrator rights here – run  sudo drive-atlas health check <drive>, or see the README");
    }
    if !why.is_empty() {
        bail!("the disk gives no SMART report ({why}) – many USB cases and memory cards don't pass it on");
    }
    if !smartctl_installed() {
        bail!("install smartmontools (smartctl) to read the disk's own health report");
    }
    Err(anyhow!(NO_SMART))
}

/// The whole disk a partition is on: /dev/sdb1 → /dev/sdb, disk4s1 → disk4, E: → /dev/pd2.
fn whole_disk(dev: &str) -> String {
    if cfg!(target_os = "linux") {
        if let Some(out) = run(Duration::from_secs(5), "lsblk", &["-ndo", "PKNAME", dev]) {
            if let Some(p) = String::from_utf8_lossy(&out).split_whitespace().next() {
                return format!("/dev/{p}");
            }
        }
        return linux_disk(dev);
    }
    if cfg!(target_os = "macos") {
        let mut d = dev.trim_start_matches("/dev/").to_string();
        if let Some(i) = d.rfind('s').filter(|&i| i > 4) {
            d.truncate(i);
        }
        return format!("/dev/{d}");
    }
    if cfg!(windows) {
        if let Some(n) = windows_disk_number(dev) {
            return format!("/dev/pd{n}");
        }
    }
    dev.to_string()
}

pub(crate) fn linux_disk(dev: &str) -> String {
    if dev.contains("nvme") || dev.contains("mmcblk") || dev.contains("loop") {
        if let Some(i) = dev.rfind('p').filter(|&i| i > 5 && all_digits(&dev[i + 1..])) {
            return dev[..i].to_string();
        }
        return dev.to_string();
    }
    dev.trim_end_matches(|c: char| c.is_ascii_digit()).to_string()
}

fn all_digits(s: &str) -> bool {
    !s.is_empty() && s.bytes().all(|c| c.is_ascii_digit())
}

fn windows_disk_number(dev: &str) -> Option<String> {
    let letter = dev.trim_end_matches([':', '\\']);
    if letter.len() != 1 {
        return None;
    }
    let out = run(
        Duration::from_secs(20),
        "powershell",
        &["-NoProfile", "-Command", &format!("(Get-Partition -DriveLetter {letter}).DiskNumber")],
    )?;
    let n = String::from_utf8_lossy(&out).trim().to_string();
    all_digits(&n).then_some(n)
}

#[derive(Deserialize, Default)]
#[serde(default)]
struct SmartctlOut {
    smartctl: SmartctlInfo,
    device: SmartctlDevice,
    model_name: String,
    model_family: String,
    serial_number: String,
    firmware_version: String,
    rotation_rate: Option<i64>,
    smart_status: SmartStatus,
    temperature: Temp,
    power_on_time: PowerOn,
    power_cycle_count: i64,
    ata_smart_attributes: Attrs,
    nvme_smart_health_information_log: Option<Nvme>,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct SmartctlInfo {
    messages: Vec<Msg>,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct Msg {
    string: String,
    severity: String,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct SmartctlDevice {
    protocol: String,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct SmartStatus {
    passed: Option<bool>,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct Temp {
    current: i32,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct PowerOn {
    hours: i64,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct Attrs {
    table: Vec<Attr>,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct Attr {
    id: i64,
    name: String,
    value: i64,
    thresh: i64,
    when_failed: String,
    raw: Raw,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct Raw {
    value: i64,
}
#[derive(Deserialize, Default)]
#[serde(default)]
struct Nvme {
    critical_warning: i64,
    temperature: i32,
    available_spare: i32,
    percentage_used: i32,
    data_units_written: i64,
    power_cycles: i64,
    power_on_hours: i64,
    unsafe_shutdowns: i64,
    media_errors: i64,
}

/// smartctl -a -j output → the report and smartctl's own messages.
pub fn parse_smartctl(out: &[u8]) -> (Option<Smart>, String) {
    let Ok(r) = serde_json::from_slice::<SmartctlOut>(out) else { return (None, String::new()) };
    let msg = r
        .smartctl
        .messages
        .iter()
        .filter(|m| m.severity == "error" || m.severity == "warning")
        .map(|m| m.string.as_str())
        .collect::<Vec<_>>()
        .join("; ");
    if r.smart_status.passed.is_none() && r.ata_smart_attributes.table.is_empty() && r.nvme_smart_health_information_log.is_none() {
        return (None, msg);
    }
    let mut s = Smart {
        source: "smartctl".into(),
        model: r.model_name.trim().to_string(),
        serial: r.serial_number,
        firmware: r.firmware_version,
        protocol: r.device.protocol,
        passed: r.smart_status.passed,
        temp_c: r.temperature.current,
        power_on_hours: r.power_on_time.hours,
        power_cycles: r.power_cycle_count,
        ..Default::default()
    };
    if s.model.is_empty() {
        s.model = r.model_family;
    }
    if let Some(rot) = r.rotation_rate {
        s.ssd = Some(rot == 0);
    }
    for a in &r.ata_smart_attributes.table {
        match a.id {
            5 => s.reallocated = a.raw.value,
            197 => s.pending = a.raw.value,
            198 => s.uncorrect = a.raw.value,
            199 => s.crc_errors = a.raw.value,
            177 | 231 | 233 if a.value > 0 && a.value <= 100 && s.wear_percent == 0 => s.wear_percent = 100 - a.value as i32,
            241 if a.name.contains("LBA") => s.written_tb = a.raw.value as f64 * 512.0 / 1e12,
            _ => {}
        }
        if a.when_failed == "now" || (a.thresh > 0 && a.value > 0 && a.value <= a.thresh) {
            s.failing.push(a.name.clone());
        }
    }
    if let Some(n) = r.nvme_smart_health_information_log {
        s.ssd = Some(true);
        s.protocol = "NVMe".into();
        s.wear_percent = n.percentage_used;
        s.spare_percent = Some(n.available_spare);
        s.media_errors = n.media_errors;
        s.unsafe_off = n.unsafe_shutdowns;
        s.written_tb = n.data_units_written as f64 * 512000.0 / 1e12;
        if s.temp_c == 0 && n.temperature > 0 {
            s.temp_c = n.temperature;
        }
        if s.power_on_hours == 0 {
            s.power_on_hours = n.power_on_hours;
        }
        if s.power_cycles == 0 {
            s.power_cycles = n.power_cycles;
        }
        if n.critical_warning != 0 {
            s.failing.push(format!("NVMe critical warning {}", n.critical_warning));
        }
    }
    (Some(s), msg)
}

fn key_values(out: &[u8], unquote: bool) -> HashMap<String, String> {
    String::from_utf8_lossy(out)
        .lines()
        .filter_map(|l| {
            let (k, v) = l.trim().split_once(':')?;
            let v = v.trim();
            Some((k.trim().to_string(), if unquote { v.trim_matches('\'') } else { v }.to_string()))
        })
        .collect()
}

/// udisksctl info -d <drive> output.
pub fn parse_udisks(out: &[u8]) -> Option<Smart> {
    let kv = key_values(out, true);
    let get = |k: &str| kv.get(k).map(|s| s.as_str());
    let mut s = Smart {
        source: "udisks".into(),
        model: get("Model").unwrap_or("").into(),
        serial: get("Serial").unwrap_or("").into(),
        firmware: get("Revision").unwrap_or("").into(),
        ..Default::default()
    };
    if let Some(r) = get("RotationRate").filter(|r| !r.is_empty()) {
        s.ssd = Some(r == "0");
    }
    let mut got = false;
    if let (Some(v), Some("true")) = (get("SmartFailing"), get("SmartEnabled")) {
        s.passed = Some(v != "true");
        got = true;
    }
    if let Some(v) = get("SmartCriticalWarning") {
        let passed = v.is_empty() || v == "[]"; // NVMe
        s.passed = Some(passed);
        got = true;
        if !passed {
            s.failing.push(format!("NVMe critical warning {v}"));
        }
    }
    if let Some(v) = get("SmartPowerOnSeconds").and_then(|v| v.parse::<i64>().ok()).filter(|v| *v > 0) {
        s.power_on_hours = v / 3600;
    }
    if let Some(v) = get("SmartPowerOnHours").and_then(|v| v.parse::<i64>().ok()).filter(|v| *v > 0) {
        s.power_on_hours = v;
    }
    if let Some(v) = get("SmartTemperature").and_then(|v| v.parse::<f64>().ok()).filter(|v| *v > 200.0) {
        s.temp_c = (v - 273.15 + 0.5) as i32; // UDisks gives Kelvin
    }
    if let Some(v) = get("SmartNumBadSectors").and_then(|v| v.parse().ok()) {
        s.reallocated = v;
    }
    if let Some(v) = get("SmartPercentUsed").and_then(|v| v.parse().ok()) {
        s.wear_percent = v;
    }
    got.then_some(s)
}

#[derive(Deserialize, Default)]
#[serde(default, rename_all = "PascalCase")]
struct WinDisk {
    health: String,
    op: String,
    media: String,
    bus: String,
    model: String,
    serial: Option<String>,
    temp: Option<i32>,
    wear: Option<i32>,
    hours: Option<i64>,
    read_err: Option<i64>,
}

/// The PowerShell storage query's JSON.
pub fn parse_windows_disk(out: &[u8]) -> Option<Smart> {
    let r: WinDisk = serde_json::from_slice(out).ok()?;
    if r.health.is_empty() {
        return None;
    }
    let passed = r.health == "Healthy";
    let mut s = Smart {
        source: "windows".into(),
        model: r.model,
        serial: r.serial.unwrap_or_default().trim().to_string(),
        protocol: r.bus,
        passed: Some(passed),
        ..Default::default()
    };
    if r.media == "SSD" || r.media == "HDD" {
        s.ssd = Some(r.media == "SSD");
    }
    s.temp_c = r.temp.unwrap_or(0);
    s.wear_percent = r.wear.unwrap_or(0);
    s.power_on_hours = r.hours.unwrap_or(0);
    s.uncorrect = r.read_err.unwrap_or(0);
    if !passed {
        s.note = format!("Windows says: {} ({})", r.health, r.op);
    }
    Some(s)
}

/// diskutil info output.
pub fn parse_diskutil(out: &[u8]) -> Option<Smart> {
    let kv = key_values(out, false);
    let st = kv.get("SMART Status").map(|s| s.as_str()).unwrap_or("");
    if st.is_empty() || st == "Not Supported" {
        return None;
    }
    let mut s = Smart {
        source: "diskutil".into(),
        model: kv.get("Device / Media Name").cloned().unwrap_or_default(),
        protocol: kv.get("Protocol").cloned().unwrap_or_default(),
        passed: Some(st == "Verified"),
        ..Default::default()
    };
    if let Some(v) = kv.get("Solid State").filter(|v| !v.is_empty()) {
        s.ssd = Some(v == "Yes");
    }
    Some(s)
}

fn system_smart(device: &str, disk: &str) -> Option<Smart> {
    if cfg!(target_os = "linux") {
        let out = run(Duration::from_secs(10), "udisksctl", &["info", "-b", disk])?;
        let kv = key_values(&out, true);
        let obj = kv.get("Drive")?;
        let name = obj.rsplit('/').next().filter(|n| !n.is_empty())?;
        return parse_udisks(&run(Duration::from_secs(10), "udisksctl", &["info", "-d", name])?);
    }
    if cfg!(windows) {
        let letter = device.trim_end_matches([':', '\\']);
        if letter.len() != 1 {
            return None;
        }
        let ps = format!(
            "$n=(Get-Partition -DriveLetter {letter}).DiskNumber; $p=Get-PhysicalDisk | Where-Object DeviceId -eq \"$n\"; \
             $r=$p | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue; \
             [pscustomobject]@{{Health=\"$($p.HealthStatus)\";Op=\"$($p.OperationalStatus)\";Media=\"$($p.MediaType)\";Bus=\"$($p.BusType)\";\
             Model=$p.FriendlyName;Serial=$p.SerialNumber;Temp=$r.Temperature;Wear=$r.Wear;Hours=$r.PowerOnHours;ReadErr=$r.ReadErrorsUncorrected}} | ConvertTo-Json -Compress"
        );
        return parse_windows_disk(&run(Duration::from_secs(30), "powershell", &["-NoProfile", "-Command", &ps])?);
    }
    if cfg!(target_os = "macos") {
        return parse_diskutil(&run(Duration::from_secs(10), "diskutil", &["info", disk])?);
    }
    None
}
