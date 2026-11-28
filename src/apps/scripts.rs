//! Shell scripts that save container volumes and virtual machines before a
//! reinstall, and install the programs again after it.

use std::collections::BTreeMap;

use super::App;

/// (before, after): run before reinstalling, and after.
pub fn scripts(apps: &[App]) -> (String, String) {
    let (mut pre, mut post): (BTreeMap<String, Vec<String>>, BTreeMap<String, Vec<String>>) = Default::default();
    for a in apps.iter().filter(|a| !a.system && !a.reinstall.is_empty()) {
        let m = if a.kind == "volume" || a.kind == "vm" { &mut pre } else { &mut post };
        m.entry(a.source.clone()).or_default().push(a.reinstall.clone());
    }
    let head = format!("#!/bin/sh\n# Made by Drive Atlas on {}.\n", chrono::Local::now().format("%Y-%m-%d"));
    let mut before = String::new();
    let mut after = String::new();
    if !pre.is_empty() {
        before = format!(
            "{head}# Run BEFORE reinstalling, in a folder on your backup drive: saves container volumes and\n# virtual machines there as files. Then copy the files Drive Atlas lists as 'copy by hand'.\nset -x\n{}",
            group(pre)
        );
    }
    if !post.is_empty() {
        after = format!(
            "{head}# Run AFTER reinstalling: installs your programs again.\n# Read it first and delete the lines you don't want. Add PPAs and other repositories first\n# (see system-config/etc/apt in the backup).\nset -x\n{}",
            group(post)
        );
    }
    (before, after)
}

fn group(m: BTreeMap<String, Vec<String>>) -> String {
    let mut b = String::new();
    for (k, mut cmds) in m {
        b += &format!("\n# {k}\n");
        cmds.sort();
        let together = [
            ("sudo apt install ", "sudo apt install -y "),
            ("sudo dnf install ", "sudo dnf install -y "),
            ("sudo pacman -S ", "sudo pacman -S --needed "),
        ];
        if let Some((prefix, with)) = together.iter().find(|(p, _)| cmds.iter().all(|c| c.starts_with(p))) {
            let names: Vec<&str> = cmds.iter().map(|c| &c[prefix.len()..]).collect();
            b += &format!("{with}{}\n", wrap_names(&names));
            continue;
        }
        for c in cmds {
            b += &c;
            b.push('\n');
        }
    }
    b
}

fn wrap_names(names: &[&str]) -> String {
    let mut b = String::new();
    for (i, n) in names.iter().enumerate() {
        if i > 0 {
            b += if i % 8 == 0 { " \\\n    " } else { " " };
        }
        b += n;
    }
    b
}
