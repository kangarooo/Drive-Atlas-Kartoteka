//! Opening files, folders and web pages with the system's own programs.

use std::path::Path;
use std::process::Stdio;
use std::time::{Duration, Instant};

use anyhow::{anyhow, bail, Result};

use crate::hidecmd::command;

fn system_opener(target: &str) -> std::process::Command {
    if cfg!(target_os = "macos") {
        let mut c = command("open");
        c.arg(target);
        c
    } else if cfg!(windows) {
        let mut c = command("rundll32");
        c.args(["url.dll,FileProtocolHandler", target]);
        c
    } else {
        let mut c = command("xdg-open");
        c.arg(target);
        c
    }
}

/// Opens a file or folder in its usual program.
pub fn open(path: &Path) -> Result<()> {
    system_opener(&path.to_string_lossy()).stdout(Stdio::null()).stderr(Stdio::null()).spawn()?;
    Ok(())
}

/// Shows a file in Finder / Explorer (on Linux: opens its folder).
pub fn reveal(path: &Path, dir: &Path) -> Result<()> {
    if cfg!(target_os = "macos") {
        command("open").arg("-R").arg(path).spawn()?;
    } else if cfg!(windows) {
        command("explorer").arg("/select,").arg(path).spawn()?;
    } else {
        open(dir)?;
    }
    Ok(())
}

/// Opens a file in a given program.
pub fn open_with(app: &str, path: &Path) -> Result<()> {
    if cfg!(target_os = "macos") {
        command("open").arg("-a").arg(app).arg(path).spawn()?;
    } else {
        command(app).arg(path).spawn()?;
    }
    Ok(())
}

fn on_path(prog: &str) -> bool {
    let Some(paths) = std::env::var_os("PATH") else { return false };
    std::env::split_paths(&paths).any(|d| {
        let p = d.join(prog);
        p.is_file() || (cfg!(windows) && d.join(format!("{prog}.exe")).is_file())
    })
}

/// Starts a program and treats a quick failure as an error; one still
/// running after a few seconds counts as success.
fn start_and_check(args: &[String]) -> Result<()> {
    let mut child = command(&args[0]).args(&args[1..]).stdout(Stdio::null()).stderr(Stdio::null()).spawn()?;
    let start = Instant::now();
    while start.elapsed() < Duration::from_secs(4) {
        if let Some(st) = child.try_wait()? {
            if st.success() {
                return Ok(());
            }
            bail!("{}: {st}", args[0]);
        }
        std::thread::sleep(Duration::from_millis(50));
    }
    Ok(())
}

/// Opens a web address in the default browser.
pub fn open_url(url: &str) -> Result<()> {
    let mut cands: Vec<Vec<String>> = Vec::new();
    let s = |v: &[&str]| v.iter().map(|x| x.to_string()).collect::<Vec<_>>();
    if cfg!(target_os = "macos") {
        cands.push(s(&["open", url]));
    } else if cfg!(windows) {
        cands.push(s(&["rundll32", "url.dll,FileProtocolHandler", url]));
    } else {
        if std::env::var_os("DISPLAY").is_none() && std::env::var_os("WAYLAND_DISPLAY").is_none() {
            bail!("no graphical desktop found (DISPLAY/WAYLAND_DISPLAY are not set)");
        }
        if let Ok(b) = std::env::var("BROWSER") {
            cands.extend(b.split(':').filter(|p| !p.is_empty()).map(|p| s(&[p, url])));
        }
        cands.push(s(&["xdg-open", url]));
        cands.push(s(&["gio", "open", url]));
        for b in [
            "sensible-browser",
            "x-www-browser",
            "firefox",
            "google-chrome",
            "chromium",
            "chromium-browser",
            "brave-browser",
            "microsoft-edge",
        ] {
            cands.push(s(&[b, url]));
        }
    }
    let mut last = None;
    for c in cands.iter().filter(|c| on_path(&c[0]) || cfg!(any(windows, target_os = "macos"))) {
        match start_and_check(c) {
            Ok(()) => return Ok(()),
            Err(e) => last = Some(e),
        }
    }
    Err(last.unwrap_or_else(|| anyhow!("no browser or xdg-open found")))
}
