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

/// Chromium-based browsers that can show a page as an app window of its own.
fn app_browsers() -> Vec<String> {
    let mut out = Vec::new();
    if cfg!(windows) {
        for base in ["ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"].iter().filter_map(|v| std::env::var(v).ok()) {
            for p in [
                r"Microsoft\Edge\Application\msedge.exe",
                r"Google\Chrome\Application\chrome.exe",
                r"BraveSoftware\Brave-Browser\Application\brave.exe",
                r"Chromium\Application\chrome.exe",
            ] {
                out.push(format!("{base}\\{p}"));
            }
        }
    } else if cfg!(target_os = "macos") {
        for app in ["Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium", "Vivaldi"] {
            out.push(format!("/Applications/{app}.app/Contents/MacOS/{app}"));
            if let Some(h) = dirs::home_dir() {
                out.push(h.join("Applications").join(format!("{app}.app")).join("Contents/MacOS").join(app).to_string_lossy().into_owned());
            }
        }
    } else {
        for b in [
            "google-chrome",
            "google-chrome-stable",
            "chromium",
            "chromium-browser",
            "brave-browser",
            "microsoft-edge",
            "microsoft-edge-stable",
            "vivaldi",
        ] {
            out.push(b.into());
        }
    }
    out
}

/// A browser that can open an app window, if any.
pub fn find_app_browser() -> Option<String> {
    if std::env::var("DRIVE_ATLAS_BROWSER").as_deref() == Ok("default") {
        return None;
    }
    app_browsers().into_iter().find(|b| if Path::new(b).is_absolute() { Path::new(b).is_file() } else { on_path(b) })
}

/// Shows a page in a window of its own, like a desktop app (a Chromium-based
/// browser in app mode with a separate profile); otherwise the default browser.
pub fn open_app_window(url: &str) -> Result<()> {
    if cfg!(target_os = "linux") && std::env::var_os("DISPLAY").is_none() && std::env::var_os("WAYLAND_DISPLAY").is_none() {
        return open_url(url);
    }
    let Some(b) = find_app_browser() else { return open_url(url) };
    let profile =
        dirs::cache_dir().map(|d| d.join("drive-atlas").join("window")).unwrap_or_else(|| std::env::temp_dir().join("drive-atlas-window"));
    let _ = std::fs::create_dir_all(&profile);
    let args = vec![
        b,
        format!("--app={url}"),
        format!("--user-data-dir={}", profile.display()),
        "--window-size=1400,900".into(),
        "--no-first-run".into(),
        "--no-default-browser-check".into(),
        "--disable-features=Translate".into(),
    ];
    if start_and_check(&args).is_err() {
        return open_url(url);
    }
    Ok(())
}
