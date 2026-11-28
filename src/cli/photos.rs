//! Photo commands: rate, cull, lightroom, folder-store.

use anyhow::{bail, Result};

use atlas::catalog::Store;
use atlas::{cull, folderstore, lrcat, ops};

use super::clean::label_of;
use crate::{color, split_target};

/// "0"–"5", "3*", "x" (reject); "" or "-" for no change.
pub fn parse_rating(s: &str) -> Result<Option<i32>> {
    let s = s.trim().to_lowercase();
    match s.as_str() {
        "" | "-" => Ok(None),
        "x" | "reject" | "rejected" => Ok(Some(-1)),
        _ => match s.trim_end_matches('*').parse::<i32>() {
            Ok(n) if (0..=5).contains(&n) => Ok(Some(n)),
            _ => bail!("rating: 0–5 stars, or x to reject"),
        },
    }
}

pub fn rate_cmd(st: &Store, target: &str, rating: Option<&str>, label: Option<&str>) -> Result<()> {
    let rating = match rating {
        Some(r) => parse_rating(r)?,
        None => None,
    };
    let label = label.map(|l| if l.eq_ignore_ascii_case("none") { String::new() } else { l.to_string() });
    if rating.is_none() && label.is_none() {
        bail!("give a rating (0–5, x) and/or --label");
    }
    let (d, p) = split_target(st, target)?;
    let roots = ops::connected_roots(st)?;
    let res = cull::set(st, &d.id, &p, roots.get(&d.id).map(|r| r.as_path()), &cull::new_session(), &cull::Change { rating, label })?;
    let stars = match res.rating {
        -1 => "rejected".to_string(),
        0 => "no stars".to_string(),
        n => "★".repeat(n as usize),
    };
    let mut line = format!("{p}: {stars}");
    if !res.label.is_empty() {
        line += &format!(" · {}", res.label);
    }
    if res.written {
        println!("{line} · saved in {}", res.sidecar);
    } else {
        println!("{line} · the drive is unplugged: written to the XMP sidecar when it is connected (drive-atlas cull sync)");
    }
    Ok(())
}

pub fn cull_cmd(st: &Store, args: &[String]) -> Result<()> {
    let Some(what) = args.first() else {
        bail!("usage: drive-atlas cull sync · drive-atlas cull sessions · drive-atlas cull undo [session]\nRate in the window app (Browse → Cull) or with drive-atlas rate");
    };
    let roots = ops::connected_roots(st)?;
    match what.as_str() {
        "sync" => {
            let r = cull::sync(st, &roots)?;
            for e in &r.errors {
                println!("  ✗ {e}");
            }
            println!("✔ {} sidecars written · {} wait for their drive · {} failed", r.written, r.waiting, r.failed);
        }
        "sessions" => {
            let ss = cull::sessions(st)?;
            if ss.is_empty() {
                println!("No ratings changed yet.");
            }
            for s in ss {
                let undone = if s.undone > 0 { format!(", {} undone", s.undone) } else { String::new() };
                let end = s.end.local_short();
                println!("  {}  {} – {}  {} changes{undone}", s.id, s.start.local_short(), end.get(11..).unwrap_or(&end), s.changes);
            }
        }
        "undo" => {
            let id = match args.get(1) {
                Some(id) => id.clone(),
                None => cull::sessions(st)?.first().map(|s| s.id.clone()).unwrap_or_default(),
            };
            if id.is_empty() {
                bail!("nothing to undo");
            }
            let r = cull::undo(st, &id, &roots)?;
            let mut line = format!("✔ {} changes of session {id} undone", r.undone);
            if r.waiting > 0 {
                line += &format!(" · {} wait for their drive (run again when it is connected)", r.waiting);
            }
            println!("{line}");
        }
        other => bail!("unknown: {other}"),
    }
    Ok(())
}

pub fn lightroom_cmd(st: &Store) -> Result<()> {
    let ks = lrcat::refresh(st, &ops::connected_roots(st)?)?;
    if ks.is_empty() {
        println!("No Lightroom catalogs (.lrcat) found on the catalogued drives.");
        return Ok(());
    }
    let label = label_of(st);
    for k in &ks {
        println!("{}:{}  read {}", color(&k.label, "\x1b[1m"), k.path, k.read.local_short());
        if !k.error.is_empty() {
            println!("  ✗ {}", k.error);
            continue;
        }
        let mut per: std::collections::BTreeMap<&str, usize> = Default::default();
        for f in k.folders() {
            *per.entry(&f.drive_id).or_insert(0) += 1;
        }
        for (id, n) in per {
            println!("  manages {n} folders on {}", label(id));
        }
        if let Some(first) = k.unmapped.first() {
            println!("  {} folders on drives not in Drive Atlas, e.g. {first}", k.unmapped.len());
        }
    }
    println!("\nPlans that would move these folders outside Lightroom are stopped (drive-atlas apply --force to do it anyway).");
    Ok(())
}

pub fn folder_store_cmd(st: &Store, target: &str, recursive: bool) -> Result<()> {
    let (d, folder) = split_target(st, target)?;
    let roots = ops::connected_roots(st)?;
    let Some(root) = roots.get(&d.id) else { bail!("{} is not connected", d.label) };
    let res = folderstore::write(st, &d.id, root, &folder, recursive)?;
    println!(
        "✔ {} written in {} folders ({} files). It travels with the folder; scans read it.",
        folderstore::NAME,
        res.folders,
        res.files
    );
    Ok(())
}
