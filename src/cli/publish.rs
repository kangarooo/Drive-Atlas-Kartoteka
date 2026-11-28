//! export, publish.

use std::io::IsTerminal;
use std::path::Path;

use anyhow::{anyhow, bail, Result};

use atlas::catalog::Store;
use atlas::{format, ops, publish};

use crate::split_target;

pub fn preset_names() -> String {
    publish::PRESETS.iter().map(|p| format!("\n  {:<10} {}", p.name, p.note)).collect()
}

pub struct ExportArgs {
    pub preset: String,
    pub size: u32,
    pub quality: u8,
    pub format: String,
    pub watermark: String,
    pub wm_pos: String,
    pub wm_size: u32,
    pub wm_opacity: u32,
    pub keep_gps: bool,
    pub strip_all: bool,
    pub recursive: bool,
    pub only: String,
}

pub fn export_cmd(st: &Store, source: &str, target: &str, a: ExportArgs) -> Result<()> {
    let mut p = publish::find_preset(&a.preset).ok_or_else(|| anyhow!("unknown preset; choose one of:{}", preset_names()))?;
    if a.size > 0 {
        p.long = a.size;
    }
    if a.quality > 0 {
        p.quality = a.quality;
    }
    let (d, folder) = split_target(st, source)?;
    let roots = ops::connected_roots(st)?;
    let Some(root) = roots.get(&d.id) else { bail!("{} is not connected; exporting needs the original photos", d.label) };
    let tty = std::io::stderr().is_terminal();
    let progress = move |done: usize, total: usize, name: &str| {
        if tty {
            eprint!("\r  {done}/{total}  {name}\x1b[K");
        }
    };
    let opt = publish::Options {
        preset: p,
        format: a.format,
        watermark: (!a.watermark.is_empty()).then(|| publish::Watermark {
            file: a.watermark.into(),
            position: a.wm_pos,
            size: a.wm_size,
            opacity: a.wm_opacity,
        }),
        keep_gps: a.keep_gps,
        strip_all: a.strip_all,
        recursive: a.recursive,
        filter: a.only,
        progress: Some(&progress),
    };
    let res = publish::export(st, &d.id, root, &folder, Path::new(target), &opt);
    if tty {
        eprint!("\r\x1b[K");
    }
    let res = res?;
    let mut total = 0;
    for it in &res.items {
        total += it.bytes;
        if !it.error.is_empty() {
            println!("  ✗ {}: {}", it.source, it.error);
        }
    }
    let mut line = format!("✔ {} copies ({}) in {}", res.done, format::size(total as i64), res.target.display());
    if res.failed > 0 {
        line += &format!(" · {} failed", res.failed);
    }
    println!("{line}");
    let gps = if a.strip_all {
        "all metadata removed"
    } else if a.keep_gps {
        "GPS location kept"
    } else {
        "GPS location removed"
    };
    println!("  {gps} · originals untouched");
    println!("Upload:  drive-atlas publish wordpress {} --site https://… --user …", res.target.display());
    println!("         drive-atlas publish rclone {} <remote>:<path>", res.target.display());
    Ok(())
}

pub struct WpArgs {
    pub site: String,
    pub user: String,
    pub app_password: String,
    pub status: String,
    pub title: String,
    pub category: String,
}

pub fn publish_cmd(target: &str, args: &[String], wp: WpArgs) -> Result<()> {
    match target {
        "rclone" => {
            let [dir, remote] = args else {
                bail!("usage: drive-atlas publish rclone <folder> <remote>:<path>   (remotes: rclone listremotes)")
            };
            publish::rclone(Path::new(dir), remote)
        }
        "wordpress" | "wp" => {
            let [dir] = args else { bail!("usage: drive-atlas publish wordpress <folder of copies> --site https://… --user …") };
            let env = |k: &str| std::env::var(k).unwrap_or_default();
            let site = if wp.site.is_empty() { env("DRIVE_ATLAS_WP_SITE") } else { wp.site };
            let user = if wp.user.is_empty() { env("DRIVE_ATLAS_WP_USER") } else { wp.user };
            let pw = if wp.app_password.is_empty() { env("DRIVE_ATLAS_WP_PASSWORD") } else { wp.app_password };
            if site.is_empty() || user.is_empty() || pw.is_empty() {
                bail!("needs --site, --user and an application password ($DRIVE_ATLAS_WP_PASSWORD).\nMake one in WordPress: Users → Profile → Application Passwords");
            }
            let res = publish::from_dir(Path::new(dir))?;
            let client = publish::WordPress { site: site.clone(), user, password: pw };
            let name = client.check()?;
            println!("Signed in to {site} as {name}. Uploading {} pictures…", res.items.len());
            let tty = std::io::stderr().is_terminal();
            let progress = move |done: usize, total: usize, _: &str| {
                if tty {
                    eprint!("\r  {done}/{total}\x1b[K");
                }
            };
            let gs = client.publish(
                &res,
                &publish::UploadOptions { status: wp.status.clone(), title: wp.title, category: wp.category, progress: Some(&progress) },
            );
            if tty {
                eprint!("\r\x1b[K");
            }
            for g in gs? {
                if !g.error.is_empty() {
                    println!("  ✗ {}: {} ({} pictures uploaded)", g.title, g.error, g.media);
                    continue;
                }
                let cat = if g.category.is_empty() { String::new() } else { format!(" in {}", g.category) };
                println!("  ✔ {}: {} pictures, {} post{cat}  {}", g.title, g.media, wp.status, g.link);
            }
            if wp.status == "draft" {
                println!("Posts are drafts: look at them in WordPress, then publish.");
            }
            Ok(())
        }
        other => bail!("unknown target {other:?}: use wordpress or rclone"),
    }
}
