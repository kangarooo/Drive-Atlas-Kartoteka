//! System settings outside the home folder worth keeping (Linux): software
//! sources, mounts, network connections, services – and package config files
//! the person changed.

use std::path::Path;

use serde::{Deserialize, Serialize};

use super::places::name_match;
use super::reinstall::Unique;

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct SysFile {
    pub path: String,
    pub why: String,
    pub size: i64,
    /// False: copy it with sudo.
    pub readable: bool,
    /// A package's config file edited since it was installed.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub changed: bool,
}

const SYSTEM_PLACES: &[(&str, &str)] = &[
    ("/etc/apt/sources.list", "software sources"),
    ("/etc/apt/sources.list.d/*", "added software sources (PPAs, Docker, Chrome, VS Code…)"),
    ("/etc/apt/keyrings/*", "keys of added software sources"),
    ("/etc/apt/trusted.gpg.d/*", "keys of added software sources"),
    ("/etc/apt/preferences.d/*", "package pinning"),
    ("/etc/yum.repos.d/*", "software sources"),
    ("/etc/pacman.conf", "software sources"),
    ("/etc/fstab", "drives mounted at start-up"),
    ("/etc/crypttab", "encrypted drives"),
    ("/etc/hosts", "names of computers on your network"),
    ("/etc/hostname", "this computer's name"),
    ("/etc/environment", "system-wide settings"),
    ("/etc/default/grub", "start-up menu settings"),
    ("/etc/docker/daemon.json", "Docker engine settings"),
    ("/etc/containers/registries.conf", "Podman registries"),
    ("/etc/rancher/k3s/config.yaml", "k3s settings"),
    ("/etc/systemd/system/*.service", "services you added"),
    ("/etc/systemd/system/*.timer", "timers you added"),
    ("/etc/NetworkManager/system-connections/*", "Wi-Fi and VPN connections (passwords)"),
    ("/etc/wireguard/*", "WireGuard VPN"),
    ("/etc/samba/smb.conf", "shared folders"),
    ("/etc/exports", "NFS shares"),
    ("/etc/ssh/sshd_config", "SSH server"),
    ("/etc/sudoers.d/*", "sudo rules"),
    ("/etc/X11/xorg.conf.d/*", "display and input settings"),
    ("/etc/udev/rules.d/*", "device rules you added"),
    ("/etc/modprobe.d/*", "driver options"),
    ("/etc/sysctl.d/*", "kernel settings"),
    ("/var/spool/cron/crontabs/*", "scheduled tasks"),
];

/// Files matching a one-level glob ("/etc/apt/sources.list.d/*"); a folder that can't be read gives nothing.
fn glob(pattern: &str) -> Vec<String> {
    let (dir, name) = pattern.rsplit_once('/').unwrap_or((".", pattern));
    if !name.contains(['*', '?']) {
        return if Path::new(pattern).exists() { vec![pattern.to_string()] } else { Vec::new() };
    }
    let mut v: Vec<String> = std::fs::read_dir(dir)
        .map(|rd| {
            rd.flatten()
                .map(|e| e.file_name().to_string_lossy().into_owned())
                .filter(|n| name_match(name, n))
                .map(|n| format!("{dir}/{n}"))
                .collect()
        })
        .unwrap_or_default();
    v.sort();
    v
}

pub fn system_config(goos: &str) -> Vec<SysFile> {
    if !cfg!(target_os = "linux") || (!goos.is_empty() && goos != "linux") {
        return Vec::new();
    }
    let mut out: Vec<SysFile> = Vec::new();
    let mut add = |p: &str, why: &str, changed: bool| {
        if out.iter().any(|f| f.path == p) {
            return;
        }
        let Ok(m) = std::fs::symlink_metadata(p) else { return };
        if !m.is_file() {
            return;
        }
        out.push(SysFile { path: p.into(), why: why.into(), size: m.len() as i64, readable: std::fs::File::open(p).is_ok(), changed });
    };
    for (g, why) in SYSTEM_PLACES {
        for m in glob(g) {
            add(&m, why, false);
        }
    }
    for p in changed_conffiles() {
        add(&p, "a program's settings you changed", true);
    }
    out.sort_by(|a, b| a.path.cmp(&b.path));
    out
}

fn changed_conffiles() -> Vec<String> {
    let Some(out) = crate::apps::run("dpkg-query", &["-W", "-f", "${Conffiles}\n"]) else { return Vec::new() };
    parse_conffiles(&out, &|p| {
        use md5::Digest;
        let b = std::fs::read(p).ok()?;
        Some(hex::encode(md5::Md5::digest(&b)))
    })
}

/// dpkg's conffile list → the ones whose content no longer matches.
pub fn parse_conffiles(out: &[u8], sum: &dyn Fn(&str) -> Option<String>) -> Vec<String> {
    String::from_utf8_lossy(out)
        .lines()
        .filter_map(|l| {
            let f: Vec<&str> = l.split_whitespace().collect();
            if f.len() < 2 || !f[0].starts_with('/') || (f.len() > 2 && f[2] == "obsolete") || f[1] == "newconffile" {
                return None;
            }
            sum(f[0]).filter(|got| got != f[1]).map(|_| f[0].to_string())
        })
        .collect()
}

/// Copies the readable system files into system-config/ and writes the helper scripts.
pub(crate) fn write_system_files(base: &Path, u: &Unique) -> Vec<String> {
    let mut errs = Vec::new();
    for f in u.system.iter().filter(|f| f.readable) {
        let dst = base.join("system-config").join(f.path.trim_start_matches('/'));
        let r = (|| -> std::io::Result<()> {
            std::fs::create_dir_all(dst.parent().unwrap())?;
            std::fs::copy(&f.path, &dst)?;
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                std::fs::set_permissions(&dst, std::fs::Permissions::from_mode(0o600))?;
            }
            Ok(())
        })();
        if let Err(e) = r {
            errs.push(format!("{}: {e}", f.path));
        }
    }
    let s = sudo_copy_script(&u.system);
    if !s.is_empty() {
        write_exec(&base.join("copy-system-settings-with-sudo.sh"), &s);
    }
    let (before, after) = crate::apps::scripts(&u.apps);
    if !before.is_empty() {
        write_exec(&base.join("save-before-reinstall.sh"), &before);
    }
    if !after.is_empty() {
        write_exec(&base.join("reinstall-apps.sh"), &after);
    }
    errs
}

pub(crate) fn write_exec(p: &Path, body: &str) {
    let _ = std::fs::write(p, body);
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = std::fs::set_permissions(p, std::fs::Permissions::from_mode(0o755));
    }
}

pub(crate) fn shq(s: &str) -> String {
    format!("'{}'", s.replace('\'', "'\\''"))
}

pub(crate) fn sudo_copy_script(fs: &[SysFile]) -> String {
    let mut b = String::new();
    for f in fs.iter().filter(|f| !f.readable) {
        let rel = format!("system-config{}", f.path);
        b += &format!(
            "sudo install -D -m 600 {} {} && sudo chown \"$(id -u):$(id -g)\" {}   # {}\n",
            shq(&f.path),
            shq(&rel),
            shq(&rel),
            f.why
        );
    }
    if b.is_empty() {
        return b;
    }
    format!(
        "#!/bin/sh\n# Made by Drive Atlas on {}.\n# Run in this backup folder BEFORE reinstalling: copies the system settings only root can read.\ncd \"$(dirname \"$0\")\" || exit 1\n{b}",
        chrono::Local::now().format("%Y-%m-%d")
    )
}

pub fn system_text(fs: &[SysFile]) -> String {
    if fs.is_empty() {
        return String::new();
    }
    let mut b = String::from("System settings outside the home folder (in system-config/):\n");
    for f in fs {
        let mark = if f.readable { "✓" } else { "!" };
        let ch = if f.changed { " (changed by you)" } else { "" };
        b += &format!("  {mark} {} – {}{ch}\n", f.path, f.why);
    }
    b += "  ! = only root can read it: run copy-system-settings-with-sudo.sh in the backup folder.\n";
    b += "  Don't copy these back blindly onto the new system: compare and take over what you need.\n";
    b
}
