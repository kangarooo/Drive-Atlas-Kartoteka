//! understand, words, index-desktop.

use std::io::IsTerminal;

use anyhow::Result;

use atlas::catalog::Store;
use atlas::{ops, understand};

pub fn understand_cmd(st: &Store, ai: bool, model: &str, drive: &str, limit: usize, redo: bool) -> Result<()> {
    let drive_id = if drive.is_empty() { String::new() } else { st.find_drive(drive)?.id };
    let tty = std::io::stderr().is_terminal();
    let progress = move |done: usize, total: usize, name: &str| {
        if tty {
            let short: String = name.chars().rev().take(50).collect::<Vec<_>>().into_iter().rev().collect();
            eprint!("\r  {done}/{total}  {short}\x1b[K");
        }
    };
    let opt = understand::Options {
        roots: ops::connected_roots(st)?,
        drive_id,
        model: ai.then(|| understand::Ollama { model: model.into(), ..Default::default() }),
        redo,
        limit,
        progress: Some(&progress),
    };
    let res = understand::run(st, opt);
    if tty {
        eprint!("\r\x1b[K");
    }
    let res = res?;
    let mut line = format!("✔ {} of {} photos tagged", res.tagged, res.photos);
    if res.described > 0 {
        line += &format!(", {} described by {}", res.described, res.model);
    }
    println!("{line}");
    if res.skipped > 0 {
        println!(
            "  {} skipped: no saved preview and the drive isn't connected (scan with --thumbs all to cover unplugged drives)",
            res.skipped
        );
    }
    if !res.error.is_empty() {
        println!("  note: {}", res.error);
    }
    if !ai && understand::Ollama::default().available().is_ok() {
        println!("A local vision model is installed: add --ai to find dogs, weddings, mountains…");
    }
    println!("Search:  drive-atlas search sunset   ·  drive-atlas search tag:dog   ·  Latvian works too: drive-atlas search saulriets");
    Ok(())
}

pub fn words_cmd(st: &Store) -> Result<()> {
    let ws = understand::words(st);
    if ws.is_empty() {
        println!("No photo words yet: run  drive-atlas understand  (add --ai with a local vision model)");
        return Ok(());
    }
    for (i, w) in ws.iter().enumerate() {
        if i >= 60 {
            println!("… {} more", ws.len() - i);
            break;
        }
        println!("  {:<22} {}", w.word, w.count);
    }
    Ok(())
}

pub fn index_desktop_cmd(st: &Store, dir: &str) -> Result<()> {
    let res = understand::write_desktop_index(st, (!dir.is_empty()).then(|| std::path::Path::new(dir)))?;
    println!("✔ {} pages for {} files in {} ({} old pages removed)", res.pages, res.files, res.dir.display(), res.removed);
    println!("Spotlight, Windows Search and KDE/GNOME search index this folder, so they find files on unplugged drives.");
    println!("Run it again after scanning to keep it up to date.");
    Ok(())
}
