//! health: the overview, and check / speed / history for one drive.

use anyhow::{bail, Result};

use atlas::catalog::{Drive, Store};
use atlas::{diskcheck, format, protect};

use super::clean::print_json;
use crate::{color, connected, fit};

const USAGE: &str = "usage:
  drive-atlas health                       every drive: full, failing (SMART) or long unplugged
  drive-atlas health check <drive>         check a connected drive now: SMART, connection, file system, write test, catalogued files
  drive-atlas health speed <drive> [--size 256]   measure write and read speed (MB; writes a temporary file, then deletes it)
  drive-atlas health history <drive>       connections, checks and speed tests over time";

pub fn level_icon(level: &str) -> String {
    let c = match level {
        diskcheck::OK => "\x1b[32m",
        diskcheck::WARN => "\x1b[33m",
        diskcheck::BAD => "\x1b[31m",
        _ => "\x1b[90m",
    };
    color(diskcheck::icon(level), c)
}

pub fn health_cmd(st: &Store, args: &[String]) -> Result<()> {
    let (mut size, mut json, mut rest) = (256u64, false, Vec::new());
    let mut it = args.iter();
    while let Some(a) = it.next() {
        match a.as_str() {
            "--json" | "-json" => json = true,
            "--size" | "-size" => {
                size = it.next().and_then(|v| v.parse().ok()).ok_or_else(|| anyhow::anyhow!("--size needs a number of MB"))?
            }
            s if s.starts_with("--size=") => size = s[7..].parse()?,
            _ => rest.push(a.as_str()),
        }
    }
    match rest.as_slice() {
        [] => overview(st, json),
        [sub @ ("check" | "speed" | "history"), drive] => one(st, sub, drive, size, json),
        _ => bail!(USAGE),
    }
}

fn overview(st: &Store, json: bool) -> Result<()> {
    let online = connected(st);
    let devs = online.iter().map(|(id, v)| (id.clone(), v.device.clone())).collect();
    let ws = protect::status::health(st, &protect::status::HealthOptions { online: devs, ..Default::default() });
    if json {
        return print_json(&ws);
    }
    if !protect::status::smart_available() {
        println!("{}", color("Tip: install smartmontools (smartctl) to also read the disks' own health reports.", "\x1b[90m"));
    }
    if ws.is_empty() {
        println!("No problems found.");
    }
    for w in &ws {
        let icon = match w.level.as_str() {
            "bad" => color("✗", "\x1b[31m"),
            "warn" => color("!", "\x1b[33m"),
            _ => color("·", "\x1b[90m"),
        };
        println!("  {icon} {:<24} {}", fit(&w.label, 24), w.text);
    }
    println!("{}", color("\nMore: drive-atlas health check <drive> · health speed <drive> · health history <drive>", "\x1b[90m"));
    Ok(())
}

fn one(st: &Store, sub: &str, drive: &str, size: u64, json: bool) -> Result<()> {
    let d = st.find_drive(drive)?;
    if sub == "history" {
        let rs = diskcheck::history(st, &d.id)?;
        if json {
            return print_json(&rs);
        }
        print_history(&d, &rs);
        return Ok(());
    }
    let online = connected(st);
    let Some(v) = online.get(&d.id) else { bail!("{} is not connected – plug it in first", d.label) };
    if sub == "check" {
        println!("Checking {}…", d.label);
        let r = diskcheck::check(st, &d, v, diskcheck::Options::default());
        let _ = diskcheck::record_report(st, &r, v);
        if json {
            return print_json(&r);
        }
        print_report(&r);
        return Ok(());
    }
    if !d.folder.is_empty() {
        bail!("a speed test is for drives, not folders");
    }
    println!("Speed test on {}: writing {size} MB, reading it back, then small random reads…", d.label);
    let mut last = String::new();
    let sp = diskcheck::speed_test(std::path::Path::new(&v.mount_point), v.free, size, &mut |phase, _| {
        if phase != last && phase != "done" {
            last = phase.to_string();
            let w = match phase {
                "write" => "writing",
                "read" => "reading",
                _ => "random reads",
            };
            println!("  {w}…");
        }
    })?;
    let _ = diskcheck::append(
        st,
        &d.id,
        diskcheck::Record { event: "speed".into(), mount: v.mount_point.clone(), speed: Some(sp.clone()), ..Default::default() },
    );
    if json {
        return print_json(&sp);
    }
    let it = diskcheck::judge(&sp);
    println!("\n{} {}", level_icon(&it.level), it.text);
    if !sp.note.is_empty() {
        println!("{}", color(&format!("  {}", sp.note), "\x1b[90m"));
    }
    let rs = diskcheck::history(st, &d.id).unwrap_or_default();
    let mut older: Vec<String> = rs
        .iter()
        .filter(|r| r.event == "speed")
        .filter_map(|r| r.speed.as_ref().map(|s| format!("{} {:.0}/{:.0}", day(&r.time), s.write_mbs, s.read_mbs)))
        .collect();
    if older.len() > 1 {
        if older.len() > 6 {
            older.drain(..older.len() - 6);
        }
        println!("{}", color(&format!("  earlier (write/read MB/s): {}", older.join(" · ")), "\x1b[90m"));
    }
    Ok(())
}

fn day(t: &atlas::gotime::GoTime) -> String {
    t.local_short().get(..10).unwrap_or("").to_string()
}

pub fn print_report(r: &diskcheck::Report) {
    for it in &r.items {
        println!("  {} {:<24} {}", level_icon(&it.level), it.name, it.text);
    }
    if let Some(s) = r.smart.as_ref().filter(|s| !s.model.is_empty() || !s.serial.is_empty()) {
        println!("{}", color(&format!("    disk: {} {} {} ({})", s.model, s.serial, s.firmware, s.source), "\x1b[90m"));
    }
    println!("\n{} {}", level_icon(&r.level), r.summary);
}

fn print_history(d: &Drive, rs: &[diskcheck::Record]) {
    if rs.is_empty() {
        println!("No history yet for {}: it starts the next time the drive is connected (or run  drive-atlas health check).", d.label);
        return;
    }
    let s = diskcheck::summarize_history(rs);
    println!(
        "{} – since {}: connected {} times ({:.0} hours), {} checks, {} speed tests, on {}\n",
        d.label,
        day(&s.first),
        s.connections,
        s.hours,
        s.checks,
        s.speed_tests,
        s.hosts.join(", ")
    );
    for r in rs {
        let when = r.time.local_short();
        match r.event.as_str() {
            "connect" => println!("  {when}  🔌 connected at {} on {}, {} free", r.mount, r.host, format::usize_fmt(r.free)),
            "disconnect" => println!("  {when}  ⏏  disconnected after {:.0} min", r.duration),
            "check" => {
                let mut parts = Vec::new();
                if let Some(sm) = &r.smart {
                    if sm.temp_c > 0 {
                        parts.push(format!("{} °C", sm.temp_c));
                    }
                    if sm.power_on_hours > 0 {
                        parts.push(format!("{} h", sm.power_on_hours));
                    }
                    if sm.reallocated + sm.pending > 0 {
                        parts.push(format!("{} bad sectors", sm.reallocated + sm.pending));
                    }
                    if sm.wear_percent > 0 {
                        parts.push(format!("{}% worn", sm.wear_percent));
                    }
                }
                let extra = if parts.is_empty() { String::new() } else { format!(" ({})", parts.join(", ")) };
                println!("  {when}  {} check: {}{extra}", level_icon(&r.level), r.summary);
            }
            "speed" => {
                if let Some(sp) = &r.speed {
                    println!(
                        "  {when}  ⏱  write {:.0} MB/s, read {:.0} MB/s, {:.0} small reads/s ({} MB)",
                        sp.write_mbs, sp.read_mbs, sp.random_iops, sp.size_mb
                    );
                }
            }
            _ => {}
        }
    }
}
