//! Extending Drive Atlas without changing it: command plugins (programs
//! named drive-atlas-plugin-<name>, run as `drive-atlas <name>`) and hooks
//! (programs in hooks/<event>/ run after an event, with JSON on stdin).

use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::{Duration, Instant};

use anyhow::Result;
use serde::Serialize;

use crate::gotime::GoTime;
use crate::hidecmd::command;

pub const EVENTS: &[&str] = &["drive-connected", "scan-done", "offload-done", "plan-applied"];
pub const PREFIX: &str = "drive-atlas-plugin-";

fn runnable(p: &Path) -> bool {
    let Ok(m) = std::fs::metadata(p) else { return false };
    if m.is_dir() {
        return false;
    }
    #[cfg(windows)]
    {
        let ext = p.extension().map(|e| e.to_string_lossy().to_lowercase()).unwrap_or_default();
        matches!(ext.as_str(), "exe" | "bat" | "cmd" | "com")
    }
    #[cfg(not(windows))]
    {
        use std::os::unix::fs::PermissionsExt;
        m.permissions().mode() & 0o111 != 0
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct Plugin {
    pub name: String,
    pub path: PathBuf,
}

/// Plugins in <home>/plugins and on the PATH (the first of a name wins).
pub fn list(home: &Path) -> Vec<Plugin> {
    let mut dirs = vec![home.join("plugins")];
    if let Some(p) = std::env::var_os("PATH") {
        dirs.extend(std::env::split_paths(&p));
    }
    let mut out: Vec<Plugin> = Vec::new();
    for dir in dirs {
        let Ok(rd) = std::fs::read_dir(&dir) else { continue };
        let mut names: Vec<String> = rd.flatten().map(|e| e.file_name().to_string_lossy().into_owned()).collect();
        names.sort();
        for n in names {
            let Some(mut name) = n.strip_prefix(PREFIX).map(String::from) else { continue };
            if cfg!(windows) {
                if let Some(i) = name.rfind('.') {
                    name.truncate(i);
                }
            }
            let p = dir.join(&n);
            if name.is_empty() || out.iter().any(|o| o.name == name) || !runnable(&p) {
                continue;
            }
            out.push(Plugin { name, path: p });
        }
    }
    out.sort_by(|a, b| a.name.cmp(&b.name));
    out
}

pub fn find(home: &Path, name: &str) -> Option<Plugin> {
    if name.is_empty() || name.contains(['/', '\\']) {
        return None;
    }
    list(home).into_iter().find(|p| p.name == name)
}

/// Runs a command plugin in this terminal; returns its exit code.
pub fn run(p: &Plugin, home: &Path, version: &str, args: &[String]) -> Result<i32> {
    let st = command(&p.path.to_string_lossy()).args(args).env("DRIVE_ATLAS_HOME", home).env("DRIVE_ATLAS_VERSION", version).status()?;
    Ok(st.code().unwrap_or(1))
}

#[derive(Clone, Debug, Serialize)]
pub struct HookResult {
    pub hook: String,
    pub ok: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub output: String,
}

/// The hook programs for an event, in name order.
pub fn hooks(home: &Path, event: &str) -> Vec<PathBuf> {
    let Ok(rd) = std::fs::read_dir(home.join("hooks").join(event)) else { return Vec::new() };
    let mut out: Vec<PathBuf> =
        rd.flatten().filter(|e| !e.file_name().to_string_lossy().starts_with('.')).map(|e| e.path()).filter(|p| runnable(p)).collect();
    out.sort();
    out
}

fn tail(s: &str, n: usize) -> &str {
    if s.len() <= n {
        return s;
    }
    let mut i = s.len() - n;
    while !s.is_char_boundary(i) {
        i += 1;
    }
    &s[i..]
}

/// Runs the hooks of an event (each for at most a minute) and logs them.
pub fn fire(home: &Path, version: &str, event: &str, payload: serde_json::Value) -> Vec<HookResult> {
    let hs = hooks(home, event);
    if hs.is_empty() {
        return Vec::new();
    }
    let body = serde_json::to_vec(&serde_json::json!({"event": event, "time": GoTime::now(), "data": payload})).unwrap_or_default();
    let mut out = Vec::new();
    for h in hs {
        let name = h.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
        let r = match run_hook(&h, home, version, event, &body) {
            Ok((ok, output)) => HookResult { hook: name, ok, output },
            Err(e) => HookResult { hook: name, ok: false, output: e.to_string() },
        };
        log_hook(home, event, &r);
        out.push(r);
    }
    out
}

fn run_hook(h: &Path, home: &Path, version: &str, event: &str, body: &[u8]) -> Result<(bool, String)> {
    let mut child = command(&h.to_string_lossy())
        .env("DRIVE_ATLAS_HOME", home)
        .env("DRIVE_ATLAS_VERSION", version)
        .env("DRIVE_ATLAS_EVENT", event)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()?;
    if let Some(mut i) = child.stdin.take() {
        let _ = i.write_all(body);
    }
    let read = |r: Option<Box<dyn Read + Send>>| {
        std::thread::spawn(move || {
            let mut s = String::new();
            if let Some(mut r) = r {
                let mut b = Vec::new();
                let _ = r.read_to_end(&mut b);
                s = String::from_utf8_lossy(&b).into_owned();
            }
            s
        })
    };
    let o = read(child.stdout.take().map(|x| Box::new(x) as Box<dyn Read + Send>));
    let e = read(child.stderr.take().map(|x| Box::new(x) as Box<dyn Read + Send>));
    let start = Instant::now();
    let status = loop {
        if let Some(st) = child.try_wait()? {
            break Some(st);
        }
        if start.elapsed() > Duration::from_secs(60) {
            let _ = child.kill();
            let _ = child.wait();
            break None;
        }
        std::thread::sleep(Duration::from_millis(20));
    };
    let text = format!("{}{}", o.join().unwrap_or_default(), e.join().unwrap_or_default());
    let mut output = tail(&text, 2000).trim().to_string();
    let ok = status.is_some_and(|s| s.success());
    if !ok && output.is_empty() {
        output = match status {
            Some(s) => s.code().map(|c| format!("exit status {c}")).unwrap_or_else(|| s.to_string()),
            None => "signal: killed (took longer than a minute)".into(),
        };
    }
    Ok((ok, output))
}

fn log_hook(home: &Path, event: &str, r: &HookResult) {
    let Ok(mut f) = std::fs::OpenOptions::new().create(true).append(true).open(home.join("hooks.log")) else { return };
    let when = chrono::Local::now().to_rfc3339_opts(chrono::SecondsFormat::Secs, true);
    let _ = writeln!(f, "{when} {event} {} {}: {}", r.hook, if r.ok { "ok" } else { "FAILED" }, r.output.replace('\n', " | "));
}

#[cfg(all(test, unix))]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    #[test]
    fn plugins_and_hooks() {
        let home = tempfile::tempdir().unwrap();
        let dir = home.path().join("hooks/scan-done");
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::create_dir_all(home.path().join("plugins")).unwrap();
        for (p, body) in
            [(dir.join("a.sh"), "#!/bin/sh\ncat\n"), (home.path().join("plugins/drive-atlas-plugin-hello"), "#!/bin/sh\nexit 3\n")]
        {
            std::fs::write(&p, body).unwrap();
            std::fs::set_permissions(&p, std::fs::Permissions::from_mode(0o755)).unwrap();
        }
        let r = fire(home.path(), "x", "scan-done", serde_json::json!({"files": 3}));
        assert!(r[0].ok && r[0].output.contains("\"files\":3"), "{r:?}");
        let p = find(home.path(), "hello").unwrap();
        assert_eq!(run(&p, home.path(), "x", &[]).unwrap(), 3);
    }
}
