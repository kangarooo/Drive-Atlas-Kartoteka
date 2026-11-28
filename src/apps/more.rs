//! Nix, developer tools (pipx, npm, cargo), containers (Docker, Podman,
//! Distrobox), clusters (kubectl, kind, minikube, k3s, MicroK8s) and virtual
//! machines (libvirt, VirtualBox, Incus/LXD, Multipass).

use std::path::{Path, PathBuf};

use serde_json::Value;

use super::{file_time, home, parse_human_size, run, App};
use crate::gotime::GoTime;

pub(crate) fn extra_bin() -> Vec<PathBuf> {
    let h = home();
    vec![
        "/home/linuxbrew/.linuxbrew/bin".into(),
        h.join(".linuxbrew/bin"),
        "/opt/homebrew/bin".into(),
        "/usr/local/bin".into(),
        h.join(".local/bin"),
        h.join(".cargo/bin"),
        h.join(".nix-profile/bin"),
        "/nix/var/nix/profiles/default/bin".into(),
        "/snap/bin".into(),
        "/usr/sbin".into(),
    ]
}

pub(crate) fn is_exec(p: &Path) -> bool {
    let Ok(m) = std::fs::metadata(p) else { return false };
    if m.is_dir() {
        return false;
    }
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        m.permissions().mode() & 0o111 != 0
    }
    #[cfg(not(unix))]
    true
}

/// A JSON array, or one JSON object per line (docker --format '{{json .}}').
fn json_lines(out: &[u8]) -> Vec<serde_json::Map<String, Value>> {
    let s = String::from_utf8_lossy(out);
    let s = s.trim();
    if s.starts_with('[') {
        return serde_json::from_str::<Vec<serde_json::Map<String, Value>>>(s).unwrap_or_default();
    }
    s.lines().filter_map(|l| serde_json::from_str(l).ok()).collect()
}

fn text(m: &serde_json::Map<String, Value>, keys: &[&str]) -> String {
    for k in keys {
        match m.get(*k) {
            Some(Value::String(s)) if !s.is_empty() => return s.clone(),
            Some(Value::Array(a)) => {
                let parts: Vec<&str> = a.iter().filter_map(|x| x.as_str()).collect();
                if !parts.is_empty() {
                    return parts.join(", ");
                }
            }
            Some(Value::Number(n)) => return n.to_string(),
            _ => {}
        }
    }
    String::new()
}

pub(crate) fn nix_apps() -> Vec<App> {
    if let Some(out) = run("nix", &["profile", "list", "--json"]) {
        let a = parse_nix_profile(&out);
        if !a.is_empty() {
            return a;
        }
    }
    run("nix-env", &["-q", "--json"]).map(|o| parse_nix_env(&o)).unwrap_or_default()
}

pub fn parse_nix_profile(out: &[u8]) -> Vec<App> {
    let Ok(v) = serde_json::from_slice::<Value>(out) else { return Vec::new() };
    let mut els: Vec<(String, &Value)> = Vec::new();
    match &v["elements"] {
        Value::Object(m) => els.extend(m.iter().map(|(k, e)| (k.clone(), e))),
        Value::Array(a) => els.extend(a.iter().map(|e| (String::new(), e))),
        _ => {}
    }
    let mut apps = Vec::new();
    for (key, e) in els {
        let attr = e["attrPath"].as_str().unwrap_or("");
        let name = if key.is_empty() { attr } else { &key };
        let short = name.rsplit('.').next().unwrap_or(name);
        let mut a = App {
            name: short.into(),
            id: attr.into(),
            source: "nix".into(),
            reinstall: format!("nix profile install nixpkgs#{short}"),
            ..Default::default()
        };
        if let Some(sp) = e["storePaths"][0].as_str() {
            a.location = sp.into();
            let base = sp.rsplit('/').next().unwrap_or(sp);
            if let Some(i) = base.find('-') {
                let nv = &base[i + 1..];
                if let Some(j) = nv.rfind('-') {
                    a.version = nv[j + 1..].into();
                }
            }
            (a.installed, a.date_kind) = file_time(Path::new(sp));
        }
        apps.push(a);
    }
    apps
}

pub fn parse_nix_env(out: &[u8]) -> Vec<App> {
    let Ok(Value::Object(m)) = serde_json::from_slice::<Value>(out) else { return Vec::new() };
    m.values()
        .map(|v| {
            let name = v["pname"].as_str().filter(|s| !s.is_empty()).or(v["name"].as_str()).unwrap_or("").to_string();
            App {
                id: name.clone(),
                version: v["version"].as_str().unwrap_or("").into(),
                source: "nix".into(),
                reinstall: format!("nix-env -iA nixpkgs.{name}"),
                name,
                ..Default::default()
            }
        })
        .collect()
}

pub(crate) fn dev_tools() -> Vec<App> {
    let mut apps = Vec::new();
    if let Some(o) = run("pipx", &["list", "--json"]) {
        apps.extend(parse_pipx(&o));
    }
    if let Some(o) = run("npm", &["ls", "-g", "--depth=0", "--json"]) {
        apps.extend(parse_npm_global(&o));
    }
    if let Some(o) = run("cargo", &["install", "--list"]) {
        apps.extend(parse_cargo_list(&o));
    }
    apps
}

fn tool(name: &str, version: &str, source: &str, reinstall: String) -> App {
    App {
        name: name.into(),
        id: name.into(),
        version: version.into(),
        source: source.into(),
        kind: "tool".into(),
        reinstall,
        ..Default::default()
    }
}

pub fn parse_pipx(out: &[u8]) -> Vec<App> {
    let Ok(v) = serde_json::from_slice::<Value>(out) else { return Vec::new() };
    v["venvs"]
        .as_object()
        .into_iter()
        .flatten()
        .map(|(name, x)| {
            tool(name, x["metadata"]["main_package"]["package_version"].as_str().unwrap_or(""), "pipx", format!("pipx install {name}"))
        })
        .collect()
}

pub fn parse_npm_global(out: &[u8]) -> Vec<App> {
    let Ok(v) = serde_json::from_slice::<Value>(out) else { return Vec::new() };
    v["dependencies"]
        .as_object()
        .into_iter()
        .flatten()
        .filter(|(n, _)| *n != "npm" && *n != "corepack")
        .map(|(name, d)| tool(name, d["version"].as_str().unwrap_or(""), "npm", format!("npm install -g {name}")))
        .collect()
}

pub fn parse_cargo_list(out: &[u8]) -> Vec<App> {
    String::from_utf8_lossy(out)
        .lines()
        .filter(|l| !l.is_empty() && !l.starts_with(' ') && l.ends_with(':'))
        .filter_map(|l| {
            let f: Vec<&str> = l.trim_end_matches(':').split_whitespace().collect();
            (f.len() >= 2).then(|| tool(f[0], f[1].trim_start_matches('v'), "cargo", format!("cargo install {}", f[0])))
        })
        .collect()
}

pub(crate) fn container_apps() -> Vec<App> {
    let mut apps = Vec::new();
    for t in ["docker", "podman"] {
        if let Some(o) = run(t, &["ps", "-a", "--format", "{{json .}}"]) {
            apps.extend(parse_containers(t, &o));
        }
        if let Some(o) = run(t, &["volume", "ls", "--format", "{{json .}}"]) {
            apps.extend(parse_volumes(t, &o));
        }
        if let Some(o) = run(t, &["images", "--format", "{{json .}}"]) {
            apps.extend(parse_images(t, &o));
        }
    }
    apps
}

pub fn parse_containers(tool: &str, out: &[u8]) -> Vec<App> {
    let mut apps = Vec::new();
    for m in json_lines(out) {
        let name = text(&m, &["Names", "Name"]).trim_start_matches('/').to_string();
        if name.is_empty() {
            continue;
        }
        let mut a = App {
            name,
            id: text(&m, &["ID", "Id"]),
            version: text(&m, &["Image"]),
            source: tool.into(),
            kind: "container".into(),
            note: format!(
                "{} – a container is made again from its image; its data lives in volumes or bind folders",
                text(&m, &["Status", "State"])
            ),
            ..Default::default()
        };
        let lb = text(&m, &["Labels"]);
        const KEY: &str = "com.docker.compose.project.working_dir=";
        if let Some(i) = lb.find(KEY) {
            let dir = lb[i + KEY.len()..].split(',').next().unwrap_or("").to_string();
            a.reinstall = format!("cd {} && {tool} compose up -d", quote(&dir));
            a.note += &format!("; started by docker compose in {dir}");
            a.location = dir;
        }
        let created = text(&m, &["CreatedAt"]);
        // "2024-05-01 10:00:00 +0300 EEST"
        let trimmed = created.rsplit_once(' ').map(|(a, _)| a).unwrap_or(&created);
        if let Ok(t) = chrono::DateTime::parse_from_str(trimmed, "%Y-%m-%d %H:%M:%S %z") {
            (a.installed, a.date_kind) = (GoTime(Some(t)), "installed".into());
        } else if let Ok(sec) = text(&m, &["Created"]).parse::<i64>() {
            if sec > 0 {
                (a.installed, a.date_kind) = (GoTime::from_unix(sec), "installed".into());
            }
        }
        apps.push(a);
    }
    apps
}

pub fn parse_volumes(tool: &str, out: &[u8]) -> Vec<App> {
    json_lines(out)
        .into_iter()
        .filter_map(|m| {
            let name = text(&m, &["Name"]);
            if name.is_empty() || (name.len() == 64 && !name.contains(['-', '_', '.'])) {
                return None; // anonymous volumes
            }
            Some(App {
                id: name.clone(),
                source: tool.into(),
                kind: "volume".into(),
                location: text(&m, &["Mountpoint"]),
                note: format!("data outside the home folder – the export command saves it as {name}.tar.gz"),
                reinstall: format!("{tool} run --rm -v {name}:/v -v \"$PWD\":/backup alpine tar czf /backup/{name}.tar.gz -C /v ."),
                name,
                ..Default::default()
            })
        })
        .collect()
}

pub fn parse_images(tool: &str, out: &[u8]) -> Vec<App> {
    let mut apps = Vec::new();
    for m in json_lines(out) {
        let mut repo = text(&m, &["Repository"]);
        if repo.is_empty() {
            repo = text(&m, &["Names"]).split(", ").next().unwrap_or("").to_string();
        }
        if repo.is_empty() || repo == "<none>" {
            continue;
        }
        let tag = text(&m, &["Tag"]);
        let mut a = App {
            name: repo.clone(),
            version: tag.clone(),
            id: text(&m, &["ID", "Id"]),
            source: tool.into(),
            kind: "image".into(),
            system: true,
            ..Default::default()
        };
        if !tag.is_empty() && tag != "<none>" {
            a.reinstall = format!("{tool} pull {repo}:{tag}");
        }
        a.size = match m.get("Size") {
            Some(Value::Number(n)) => n.as_f64().unwrap_or(0.0) as i64,
            _ => parse_human_size(&text(&m, &["Size"])),
        };
        apps.push(a);
    }
    apps
}

pub(crate) fn distroboxes() -> Vec<App> {
    run("distrobox", &["list", "--no-color"]).map(|o| parse_distrobox(&o)).unwrap_or_default()
}

pub fn parse_distrobox(out: &[u8]) -> Vec<App> {
    String::from_utf8_lossy(out)
        .lines()
        .enumerate()
        .filter_map(|(i, l)| {
            let f: Vec<&str> = l.split('|').collect();
            if i == 0 || f.len() < 4 {
                return None;
            }
            let (name, image) = (f[1].trim(), f[3].trim());
            Some(App {
                name: name.into(),
                id: f[0].trim().into(),
                version: image.into(),
                source: "distrobox".into(),
                kind: "container".into(),
                note: "shares your home folder; programs installed inside it are lost with the container".into(),
                reinstall: format!("distrobox create --name {name} --image {image}"),
                ..Default::default()
            })
        })
        .collect()
}

pub(crate) fn clusters() -> Vec<App> {
    let mut apps = Vec::new();
    if let Some(o) = run("kubectl", &["config", "get-contexts", "-o", "name"]) {
        for c in String::from_utf8_lossy(&o).split_whitespace() {
            apps.push(App {
                name: c.into(),
                id: c.into(),
                source: "kubernetes".into(),
                kind: "cluster".into(),
                note: "the connection is in ~/.kube/config; workloads live in the cluster (export them with kubectl or keep your manifests / Helm charts)".into(),
                ..Default::default()
            });
        }
    }
    if let Some(o) = run("kind", &["get", "clusters"]) {
        for c in String::from_utf8_lossy(&o).split_whitespace() {
            if c == "No" {
                break;
            }
            apps.push(App {
                name: format!("kind-{c}"),
                id: c.into(),
                source: "kind".into(),
                kind: "cluster".into(),
                reinstall: format!("kind create cluster --name {c}"),
                note: "a kind cluster runs in Docker and is lost with it – keep your manifests".into(),
                ..Default::default()
            });
        }
    }
    if let Some(o) = run("minikube", &["profile", "list", "-o", "json"]) {
        if let Ok(v) = serde_json::from_slice::<Value>(&o) {
            for p in v["valid"].as_array().into_iter().flatten() {
                let n = p["Name"].as_str().unwrap_or("");
                apps.push(App {
                    name: format!("minikube {n}"),
                    id: n.into(),
                    source: "minikube".into(),
                    kind: "cluster".into(),
                    reinstall: format!("minikube start -p {n}"),
                    note: "settings in ~/.minikube/profiles; the cluster's disk is not kept".into(),
                    ..Default::default()
                });
            }
        }
    }
    for (path, name, note) in [
        (
            "/etc/rancher/k3s/k3s.yaml",
            "k3s",
            "k3s runs as a system service: copy /etc/rancher/k3s and /var/lib/rancher/k3s/server (with sudo), or k3s etcd-snapshot save",
        ),
        (
            "/var/snap/microk8s/current/credentials/client.config",
            "microk8s",
            "microk8s: sudo microk8s dbctl backup, or keep your manifests",
        ),
    ] {
        if Path::new(path).exists() {
            apps.push(App {
                name: name.into(),
                id: name.into(),
                source: name.into(),
                kind: "cluster".into(),
                location: path.into(),
                note: note.into(),
                ..Default::default()
            });
        }
    }
    apps
}

pub(crate) fn virtual_machines() -> Vec<App> {
    let mut apps = Vec::new();
    for uri in ["qemu:///session", "qemu:///system"] {
        if let Some(o) = run("virsh", &["-c", uri, "list", "--all", "--name"]) {
            for n in String::from_utf8_lossy(&o).split_whitespace() {
                let mut a = App {
                    name: n.into(),
                    id: n.into(),
                    source: "libvirt".into(),
                    kind: "vm".into(),
                    note: "virt-manager / GNOME Boxes. Save the definition (virsh dumpxml) and the disk image".into(),
                    reinstall: format!("virsh -c {uri} dumpxml {n} > {n}.xml"),
                    ..Default::default()
                };
                if uri == "qemu:///system" {
                    a.note += " – the disk is in /var/lib/libvirt/images: copy it with sudo";
                    a.location = "/var/lib/libvirt/images".into();
                }
                apps.push(a);
            }
        }
    }
    if let Some(o) = run("VBoxManage", &["list", "vms"]) {
        apps.extend(parse_vbox_list(&o));
    }
    for t in ["incus", "lxc"] {
        if let Some(o) = run(t, &["list", "--format", "json"]) {
            for m in json_lines(&o) {
                let n = text(&m, &["name"]);
                if n.is_empty() {
                    continue;
                }
                apps.push(App {
                    id: n.clone(),
                    source: t.into(),
                    kind: "vm".into(),
                    version: text(&m, &["type"]),
                    note: format!("{} – {t} instance; export it to a file with the command", text(&m, &["status"])),
                    reinstall: format!("{t} export {n} {n}.tar.gz"),
                    name: n,
                    ..Default::default()
                });
            }
            break;
        }
    }
    if let Some(o) = run("multipass", &["list", "--format", "json"]) {
        if let Ok(v) = serde_json::from_slice::<Value>(&o) {
            for x in v["list"].as_array().into_iter().flatten() {
                let s = |k: &str| x[k].as_str().unwrap_or("").to_string();
                apps.push(App {
                    name: s("name"),
                    id: s("name"),
                    source: "multipass".into(),
                    kind: "vm".into(),
                    version: s("release"),
                    note: format!("{} – multipass VM; copy files out with multipass transfer", s("state")),
                    ..Default::default()
                });
            }
        }
    }
    apps
}

pub fn parse_vbox_list(out: &[u8]) -> Vec<App> {
    String::from_utf8_lossy(out)
        .lines()
        .filter_map(|l| {
            let l = l.trim();
            let end = l.rfind('"').filter(|e| l.starts_with('"') && *e > 0)?;
            let name = &l[1..end];
            Some(App {
                name: name.into(),
                id: l[end + 1..].trim().trim_matches(['{', '}']).into(),
                source: "virtualbox".into(),
                kind: "vm".into(),
                note: "its folder in ~/VirtualBox VMs holds the disk – large; export it as an appliance to move it".into(),
                reinstall: format!("VBoxManage export {} -o {}", quote(name), quote(&format!("{name}.ova"))),
                ..Default::default()
            })
        })
        .collect()
}

pub(crate) fn quote(s: &str) -> String {
    if s.contains([' ', '\'', '"', '$', '&', ';', '|', '<', '>', '(', ')']) {
        format!("'{}'", s.replace('\'', "'\\''"))
    } else {
        s.to_string()
    }
}
