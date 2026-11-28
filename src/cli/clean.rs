//! Clean-up commands: duplicates, similar photos, RAW+JPEG pairs and plans.

use std::collections::HashMap;
use std::io::IsTerminal;
use std::path::PathBuf;

use anyhow::{bail, Result};

use atlas::catalog::Store;
use atlas::{dupes, format, ops, query, similar};

use crate::{color, connected};

fn col(s: &str, code: &str) -> String {
    color(s, &format!("\x1b[{code}m"))
}

fn progress_line(what: &'static str) -> impl FnMut(usize, usize) {
    let tty = std::io::stderr().is_terminal();
    move |done, total| {
        if tty {
            eprint!("\r  {what} {done}/{total}\x1b[K");
        }
    }
}

fn clear_progress() {
    if std::io::stderr().is_terminal() {
        eprint!("\r\x1b[K");
    }
}

fn dot(online: bool) -> String {
    if online {
        col("●", "32")
    } else {
        col("○", "90")
    }
}

fn base(p: &str) -> &str {
    p.rsplit('/').next().unwrap_or(p)
}

pub fn print_json<T: serde::Serialize>(v: &T) -> Result<()> {
    println!("{}", serde_json::to_string_pretty(v)?);
    Ok(())
}

fn drive_id(st: &Store, d: &str) -> Result<String> {
    Ok(if d.is_empty() { String::new() } else { st.find_drive(d)?.id })
}

pub fn label_of(st: &Store) -> impl Fn(&str) -> String + '_ {
    move |id: &str| st.drive(id).map(|d| d.label).unwrap_or_else(|| id.to_string())
}

pub fn dupes_cmd(st: &Store, min_size: &str, quick: bool, limit: usize, drive: &str, json: bool) -> Result<()> {
    let min = query::parse_size(min_size)?;
    let online: HashMap<String, PathBuf> = connected(st).into_iter().map(|(id, v)| (id, PathBuf::from(v.mount_point))).collect();
    let mut p = progress_line("comparing candidates");
    let mut groups = dupes::find(st, dupes::Options { min_size: min, online, quick_only: quick, progress: Some(&mut p) })?;
    clear_progress();
    if !drive.is_empty() {
        let id = st.find_drive(drive)?.id;
        groups.retain(|g| g.members.iter().any(|m| m.drive_id == id));
    }
    if json {
        let v: Vec<serde_json::Value> = groups
            .iter()
            .map(|g| {
                serde_json::json!({
                    "size": g.size, "hash": g.hash, "exact": g.exact,
                    "members": g.members.iter().map(|m| serde_json::json!({
                        "drive": m.drive_id, "path": m.path, "online": m.online, "mtime": m.mod_time,
                    })).collect::<Vec<_>>(),
                })
            })
            .collect();
        return print_json(&v);
    }
    let label = label_of(st);
    let wasted: i64 = groups.iter().map(|g| g.wasted()).sum();
    for (i, g) in groups.iter().enumerate() {
        if limit > 0 && i >= limit {
            println!("… {} more groups (use --limit 0)", groups.len() - i);
            break;
        }
        let kind = if g.exact { "identical" } else { "very likely identical (some copies offline, compared by quick hash)" };
        println!("{}  {} copies · {} each · {kind}", col(base(&g.members[0].path), "1"), g.members.len(), format::size(g.size));
        for m in &g.members {
            println!("   {} {}:{}", dot(m.online), label(&m.drive_id), m.path);
        }
    }
    println!("\n{} duplicate groups · {} could be freed", groups.len(), format::size(wasted));
    println!("Nothing was changed. Copies on backup drives are usually there on purpose.");
    Ok(())
}

pub fn similar_cmd(st: &Store, threshold: u32, drive: &str, limit: usize, json: bool) -> Result<()> {
    let id = drive_id(st, drive)?;
    let roots = ops::connected_roots(st)?;
    let mut p = progress_line("reading photos");
    let gs = similar::find(st, similar::Options { threshold, roots, drive_id: id, progress: Some(&mut p) })?;
    clear_progress();
    if json {
        return print_json(&gs);
    }
    if gs.is_empty() {
        println!("No similar photos found. Photos on unplugged drives are compared only if they");
        println!("were read before (scan with --thumbs all, or run drive-atlas similar while connected).");
        return Ok(());
    }
    for (i, g) in gs.iter().enumerate() {
        if limit > 0 && i >= limit {
            println!("… {} more groups (use --limit 0)", gs.len() - i);
            break;
        }
        println!("{} {} photos · {}", col(&format!("{:3}.", i + 1), "90"), g.photos.len(), g.note);
        for p in &g.photos {
            let mut extra = String::new();
            if !p.pair.is_empty() {
                extra = col(&format!(" + {}", base(&p.pair)), "90");
            }
            if p.exact {
                extra += &col("  (identical file)", "90");
            }
            println!("      {} {}:{}{extra}  {}", dot(p.online), p.label, p.path, format::size(p.size));
        }
    }
    println!("\nNothing was changed. RAW+JPEG pairs count as one photo.");
    Ok(())
}

pub fn pairs_cmd(st: &Store, drive: &str, all: bool, json: bool) -> Result<()> {
    let pf = similar::pairs(st, &drive_id(st, drive)?)?;
    if json {
        return print_json(&pf);
    }
    let (mut pairs, mut lone) = (0, 0);
    for f in &pf {
        pairs += f.pairs;
        let n = f.lone_raw.len() + f.lone_jpeg.len();
        lone += n;
        if n == 0 && !all {
            continue;
        }
        let mut line = format!("{}:{}  {} pairs", f.label, f.folder, f.pairs);
        if !f.lone_raw.is_empty() {
            line += &format!(" · {} RAW without JPEG", f.lone_raw.len());
        }
        if !f.lone_jpeg.is_empty() {
            line += &format!(" · {} JPEG without RAW", f.lone_jpeg.len());
        }
        println!("{line}");
        for ps in [&f.lone_raw, &f.lone_jpeg] {
            for (i, p) in ps.iter().enumerate() {
                if i >= 5 {
                    println!("      … {} more", ps.len() - i);
                    break;
                }
                println!("      {}", base(p));
            }
        }
    }
    println!("\n{pairs} RAW+JPEG pairs in {} folders · {lone} files without their partner", pf.len());
    Ok(())
}

pub fn plans_cmd(st: &Store, json: bool) -> Result<()> {
    let ps = ops::list(st)?;
    if json {
        return print_json(&ps);
    }
    if ps.is_empty() {
        println!("No plans yet. Make one with drive-atlas versions/folders/flatten --plan <number>.");
        return Ok(());
    }
    for p in &ps {
        let c = p.counts();
        let mut extra = String::new();
        for k in [ops::DONE, ops::WAITING, ops::FAILED, ops::UNDONE] {
            if let Some(n) = c.get(k).filter(|n| **n > 0) {
                extra += &format!(", {n} {k}");
            }
        }
        println!("{}  {:<11} {}  ({} steps{extra})  {}", col(&p.id, "1"), p.state(), p.title, p.steps.len(), p.created.local_short());
    }
    Ok(())
}

pub fn plan_cmd(st: &Store, args: &[String]) -> Result<()> {
    match args {
        [rm, id] if matches!(rm.as_str(), "rm" | "remove" | "delete") => {
            ops::remove(st, id)?;
            println!("Plan removed (nothing on your drives changed).");
            Ok(())
        }
        [id] => {
            let p = ops::load(st, id)?;
            println!("{}  {} · {} · {} steps\n", col(&p.id, "1"), p.title, p.state(), p.steps.len());
            let label = label_of(st);
            for (i, s) in p.steps.iter().enumerate() {
                let status = if s.status.is_empty() { "to do" } else { &s.status };
                println!("{:4}. [{status}] {}", i + 1, ops::describe(s, &label));
                if !s.note.is_empty() {
                    println!("        {}", col(&s.note, "90"));
                }
                if !s.error.is_empty() {
                    println!("        {}", col(&format!("✗ {}", s.error), "31"));
                }
            }
            Ok(())
        }
        _ => bail!("usage: drive-atlas plan <id>   ·   drive-atlas plan rm <id>"),
    }
}

pub fn apply_cmd(st: &Store, id: &str, dry: bool, force: bool) -> Result<()> {
    let mut p = ops::load(st, id)?;
    let cs = atlas::lrcat::conflicts(st, &p);
    if !cs.is_empty() {
        println!("{}", col(&format!("Lightroom: {}", atlas::lrcat::describe(&cs)), "33"));
        if !force && !dry {
            bail!("not applied; add --force to apply anyway");
        }
    }
    let roots = ops::connected_roots(st)?;
    let res = ops::apply(st, &mut p, &roots, dry)?;
    for l in &res.lines {
        println!("{l}");
    }
    if dry {
        println!(
            "\nDry run: {} steps would be done, {} wait for a drive, {} would fail. Nothing changed.",
            res.done, res.waiting, res.failed
        );
        return Ok(());
    }
    if res.done > 0 {
        crate::fire_hooks(
            st,
            "plan-applied",
            serde_json::json!({"plan": p.id, "kind": p.kind, "title": p.title, "done": res.done, "waiting": res.waiting, "failed": res.failed}),
        );
    }
    println!("\n{} done, {} waiting for a drive, {} failed. Undo with: drive-atlas undo {}", res.done, res.waiting, res.failed, p.id);
    if res.waiting > 0 {
        println!("Connect the missing drives and run drive-atlas apply {} again to finish.", p.id);
    }
    Ok(())
}

pub fn undo_cmd(st: &Store, id: &str) -> Result<()> {
    let mut p = ops::load(st, id)?;
    let roots = ops::connected_roots(st)?;
    let res = ops::undo(st, &mut p, &roots)?;
    for l in &res.lines {
        println!("{l}");
    }
    println!("\n{} steps undone, {} wait for a drive, {} could not be undone.", res.done, res.waiting, res.failed);
    Ok(())
}

/// "<drive>:<path>" on a connected drive, or a plain file path.
fn local_path(st: &Store, roots: &ops::Roots, r: &str) -> Result<PathBuf> {
    let p = std::path::Path::new(r);
    if p.exists() {
        return Ok(std::fs::canonicalize(p)?);
    }
    let Some((dref, rel)) = r.split_once(':').filter(|(_, p)| !p.is_empty()) else {
        bail!("{r}: give <drive>:<path> or a file path");
    };
    let d = st.find_drive(dref)?;
    match roots.get(&d.id) {
        Some(root) => Ok(root.join(rel.trim_matches('/'))),
        None => {
            let mut msg = format!("{} is not connected", d.label);
            if !d.location.is_empty() {
                msg += &format!(" (kept at: {})", d.location);
            }
            bail!(msg)
        }
    }
}

fn quote(s: &str) -> String {
    if s.is_empty() {
        "(empty)".into()
    } else {
        format!("{s:?}")
    }
}

pub fn diff_cmd(st: &Store, a: &str, b: &str, all: bool, image: &str, json: bool) -> Result<()> {
    let roots = ops::connected_roots(st)?;
    let (pa, pb) = (local_path(st, &roots, a)?, local_path(st, &roots, b)?);
    let r = atlas::diff::files(&pa, &pb)?;
    if json {
        return print_json(&r);
    }
    println!("{}\n  A  {a}  ({})\n  B  {b}  ({})\n", col(&r.summary, "1"), format::size(r.size_a), format::size(r.size_b));
    let max = if all { usize::MAX } else { 200 };
    match r.kind.as_str() {
        "text" => {
            for (i, l) in r.lines.iter().enumerate() {
                if i >= max {
                    println!("… {} more lines (use --all)", r.lines.len() - i);
                    break;
                }
                match l.op {
                    b'+' => println!("{}", col(&format!("+ {}", l.text), "32")),
                    b'-' => println!("{}", col(&format!("- {}", l.text), "31")),
                    b'~' => println!("{}", col(&format!("  {}", l.text), "90")),
                    _ => println!("  {}", l.text),
                }
            }
        }
        "sheet" => {
            for (i, c) in r.cells.iter().enumerate() {
                if i >= max {
                    println!("… {} more cells (use --all)", r.cells.len() - i);
                    break;
                }
                println!("  {}!{:<6} {} → {}", c.sheet, c.reference, col(&quote(&c.old), "31"), col(&quote(&c.new), "32"));
            }
        }
        "image" => {
            if !image.is_empty() && !r.image.is_empty() {
                std::fs::write(image, &r.image)?;
                println!("Difference picture (changes in red): {image}");
            } else {
                println!("Save a picture of the differences with --image diff.png");
            }
        }
        _ => {}
    }
    Ok(())
}
