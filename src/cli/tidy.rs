//! Commands that suggest clean-ups and save them as plans: versions,
//! folders, flatten, rename-files, sort, organize.

use std::collections::HashMap;

use anyhow::{bail, Result};

use atlas::catalog::Store;
use atlas::ops::{self, Plan};
use atlas::{format, organize, tidy, versions};

use super::clean::{label_of, print_json};
use crate::{color, connected, split_target};

fn col(s: &str, code: &str) -> String {
    color(s, &format!("\x1b[{code}m"))
}

fn dot(online: bool) -> String {
    if online {
        col("●", "32")
    } else {
        col("○", "90")
    }
}

fn num(i: usize) -> String {
    col(&format!("{:3}.", i + 1), "90")
}

fn online_set(st: &Store) -> HashMap<String, bool> {
    connected(st).into_keys().map(|k| (k, true)).collect()
}

fn drive_id(st: &Store, d: &str) -> Result<String> {
    Ok(if d.is_empty() { String::new() } else { st.find_drive(d)?.id })
}

/// "3", "1,4" or "all" → indexes.
fn pick(s: &str, n: usize) -> Result<Option<Vec<usize>>> {
    if s.is_empty() {
        return Ok(None);
    }
    if s == "all" {
        return Ok(Some((0..n).collect()));
    }
    s.split(',')
        .map(|p| match p.trim().parse::<usize>() {
            Ok(i) if i >= 1 && i <= n => Ok(i - 1),
            _ => bail!("--plan: {p:?} is not a number from the list (1–{n}) or \"all\""),
        })
        .collect::<Result<Vec<_>>>()
        .map(Some)
}

fn save_plans(st: &Store, ps: Vec<Plan>) -> Result<()> {
    if ps.is_empty() {
        return Ok(());
    }
    println!();
    for mut p in ps {
        if p.steps.is_empty() {
            println!("Nothing to do for: {}", p.title);
            continue;
        }
        ops::save(st, &mut p)?;
        println!("Saved plan {}: {} ({} steps)", col(&p.id, "1"), p.title, p.steps.len());
    }
    println!("\nLook at it:      drive-atlas plan <id>");
    println!("Try it safely:   drive-atlas apply <id> --dry-run");
    println!("Do it:           drive-atlas apply <id>      (undo any time: drive-atlas undo <id>)");
    Ok(())
}

fn date(unix: i64) -> String {
    organize::format_date(unix, "YYYY-MM-DD")
}

pub fn versions_cmd(st: &Store, drive: &str, all_types: bool, plan: &str, collect: bool, limit: usize, json: bool) -> Result<()> {
    let fams = versions::find(st, &versions::Options { online: online_set(st), drive_id: drive_id(st, drive)?, all_kinds: all_types })?;
    if json {
        return print_json(&fams);
    }
    if fams.is_empty() {
        println!("No documents in several versions found.");
        return Ok(());
    }
    for (i, f) in fams.iter().enumerate() {
        if limit > 0 && i >= limit {
            println!("… {} more (use --limit 0)", fams.len() - i);
            break;
        }
        println!("{} {}  {} versions, {} files", num(i), col(&f.name, "1"), f.versions, f.members.len());
        for (j, m) in f.members.iter().enumerate() {
            let tag = if m.main {
                col("  ← newest, keep as main", "32")
            } else if m.copy >= 0 {
                col(&format!("  = copy of #{}", m.copy + 1), "90")
            } else if !m.suggested.is_empty() {
                col(&format!("  → {}", m.suggested), "33")
            } else {
                String::new()
            };
            println!("      {} {} {}:{}  {} · {}{tag}", j + 1, dot(m.online), m.label, m.path, format::size(m.size), date(m.mod_time));
        }
    }
    let Some(idx) = pick(plan, fams.len())? else {
        println!("\nCompare two versions:  drive-atlas diff <drive>:<path> <drive>:<path>");
        println!("Rename older versions: drive-atlas versions --plan <number> [--collect]");
        return Ok(());
    };
    let mode = if collect { versions::COLLECT } else { versions::RENAME_IN_PLACE };
    save_plans(st, idx.into_iter().map(|i| versions::plan(&fams[i], mode)).collect())
}

pub fn folders_cmd(st: &Store, drive: &str, min_files: usize, plan: &str, limit: usize, json: bool) -> Result<()> {
    let ms = tidy::compare(
        st,
        &tidy::CompareOptions { online: online_set(st), min_files, drive_id: drive_id(st, drive)?, ..Default::default() },
    )?;
    if json {
        return print_json(&ms);
    }
    if ms.is_empty() {
        println!("No folders with copies of each other's files found.");
        return Ok(());
    }
    let wasted: i64 = ms.iter().map(|m| m.wasted).sum();
    for (i, m) in ms.iter().enumerate() {
        if limit > 0 && i >= limit {
            println!("… {} more (use --limit 0)", ms.len() - i);
            break;
        }
        let here = col("  ← keep here", "32");
        let (ka, kb) = if m.keep == "a" { (here.as_str(), "") } else { ("", here.as_str()) };
        println!(
            "{} {}  {} · {} same, {} only in A, {} only in B, {} changed · {} held twice",
            num(i),
            col(&m.relation, "1"),
            m.summary,
            m.common,
            m.only_a,
            m.only_b,
            m.changed,
            format::size(m.wasted)
        );
        println!("      A {} {}:{}  ({} files){ka}", dot(m.a.online), m.a.label, m.a.path, m.a.files);
        println!("      B {} {}:{}  ({} files){kb}", dot(m.b.online), m.b.label, m.b.path, m.b.files);
        println!("        best home: {}", m.reason);
    }
    println!("\n{} related folder pairs · {} held more than once", ms.len(), format::size(wasted));
    let Some(idx) = pick(plan, ms.len())? else {
        println!("Bring missing files into the best folder: drive-atlas folders --plan <number>");
        return Ok(());
    };
    save_plans(st, idx.into_iter().map(|i| tidy::merge_plan(st, &ms[i])).collect())
}

pub fn flatten_cmd(st: &Store, drive: &str, plan: &str, limit: usize, json: bool) -> Result<()> {
    let fl = tidy::find_flatten(st, &tidy::FlattenOptions { online: online_set(st), drive_id: drive_id(st, drive)? })?;
    if json {
        return print_json(&fl);
    }
    if fl.is_empty() {
        println!("No needlessly nested folders found.");
        return Ok(());
    }
    for (i, f) in fl.iter().enumerate() {
        if limit > 0 && i >= limit {
            println!("… {} more (use --limit 0)", fl.len() - i);
            break;
        }
        println!("{} {} {}:{}  ← {}", num(i), dot(f.online), f.label, col(&f.inner, "1"), f.reason);
        println!("      after: {}   ({} items move up)", f.after, f.items);
    }
    let Some(idx) = pick(plan, fl.len())? else {
        println!("\nFolders other programs rely on (DCIM, Lightroom, .git, RAW/Edited/Export) are never flattened.");
        println!("Make a plan: drive-atlas flatten --plan <number>   (or --plan all)");
        return Ok(());
    };
    save_plans(st, idx.into_iter().map(|i| tidy::flatten_plan(st, &fl[i])).collect())
}

pub const TEMPLATE_HELP: &str = "Fields: {name} {ext} {date:YYYY-MM-DD} (capture date, else modified; YYYY YY MM DD hh mm ss)
        {seq} {seq:4} (number in date order) {folder} {parent} {camera} {drive}
        {anything} with --set anything=value, e.g. --set client=Smith";

fn show_plan(st: &Store, p: Plan, save: bool, limit: usize) -> Result<()> {
    if p.steps.is_empty() {
        println!("Nothing to do: every file already has that name or place.");
        return Ok(());
    }
    let label = label_of(st);
    for (i, s) in p.steps.iter().enumerate() {
        if limit > 0 && i >= limit {
            println!("… {} more steps", p.steps.len() - i);
            break;
        }
        println!("  {}", ops::describe(s, &label));
    }
    if !save {
        println!("\nPreview only ({} steps). Add --plan to save it as a plan you can apply and undo.", p.steps.len());
        return Ok(());
    }
    save_plans(st, vec![p])
}

pub struct OrganizeArgs {
    pub recursive: bool,
    pub only: String,
    pub set: Vec<String>,
    pub plan: bool,
    pub limit: usize,
}

impl OrganizeArgs {
    fn options(&self) -> Result<organize::Options> {
        let mut vars = HashMap::new();
        for s in &self.set {
            match s.split_once('=') {
                Some((k, v)) if !k.trim().is_empty() => {
                    vars.insert(k.trim().to_string(), v.to_string());
                }
                _ => bail!("use --set name=value"),
            }
        }
        Ok(organize::Options { recursive: self.recursive, filter: self.only.clone(), vars })
    }
}

pub fn rename_cmd(st: &Store, target: &str, template: &str, a: &OrganizeArgs) -> Result<()> {
    let (d, folder) = split_target(st, target)?;
    let p = organize::rename_plan(st, &d.id, &folder, template, &a.options()?)?;
    show_plan(st, p, a.plan, a.limit)
}

pub fn sort_cmd(st: &Store, target: &str, pattern: &str, to_root: bool, in_parent: bool, a: &OrganizeArgs) -> Result<()> {
    let (d, folder) = split_target(st, target)?;
    let place = if to_root {
        organize::IN_ROOT
    } else if in_parent {
        organize::IN_PARENT
    } else {
        organize::IN_FOLDER
    };
    let p = organize::sort_plan(st, &d.id, &folder, pattern, place, &a.options()?)?;
    show_plan(st, p, a.plan, a.limit)
}

pub fn organize_cmd(st: &Store, drive: &str, min_days: usize, json: bool) -> Result<()> {
    let fs = organize::messy(st, &organize::SuggestOptions { online: online_set(st), drive_id: drive_id(st, drive)?, min_days })?;
    if json {
        return print_json(&fs);
    }
    if fs.is_empty() {
        println!("No folders that need sorting found.");
        return Ok(());
    }
    for (i, f) in fs.iter().enumerate() {
        let shown = if f.folder.is_empty() { "/" } else { &f.folder };
        println!("{} {} {}:{}  {} files · {}", num(i), dot(f.online), f.label, col(shown, "1"), f.files, f.reason);
        let flag = if f.place == organize::IN_PARENT { " --in-parent" } else { "" };
        println!("      e.g.  drive-atlas sort \"{}:{}\" \"{}\"{flag} --plan   →  {}", f.label, f.folder, f.pattern, f.example);
    }
    println!(
        "\nRename files too:  drive-atlas rename-files <drive>:<folder> \"{{date:YYYYMMDD}}_{{client}}_{{seq:4}}\" --set client=Smith"
    );
    Ok(())
}
