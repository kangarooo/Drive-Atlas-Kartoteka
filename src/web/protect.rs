//! The Protect pages: one-drive-only folders, warnings, card offloads,
//! before-reinstall backups and restores, backups and disk images.

use std::path::Path;
use std::sync::Arc;

use serde::Deserialize;
use serde_json::json;

use super::http::{Request, Response};
use super::Server;
use crate::drives;
use crate::ops;
use crate::protect::archive::{self, RestoreOptions, FORMATS, FORMAT_FOLDER, FORMAT_VAULT, NEED_PASSWORD};
use crate::protect::offload::{offload, OffloadOptions, Target};
use crate::protect::reinstall::{backup_unique, home_entry, select, SelectOptions, Unique};
use crate::protect::{appsreport, image, kb, status};

#[derive(Deserialize, Default, Clone)]
#[serde(default)]
struct TargetReq {
    #[serde(alias = "Drive")]
    drive: String,
    #[serde(alias = "Folder")]
    folder: String,
}

impl Server {
    pub(super) fn protect_status(&self, r: &Request) -> Response {
        let opt = status::StatusOptions { drive_id: r.q("d").into(), all: r.q("all") == "1", ..Default::default() };
        match status::backup_status(&self.store, &opt) {
            Ok(ss) => Response::json(&json!({"shoots": ss})),
            Err(e) => Response::fail(500, &e.to_string()),
        }
    }

    pub(super) fn protect_health(self: &Arc<Self>) -> Response {
        self.refresh(true);
        let devs = self.lock().online.iter().map(|(id, v)| (id.clone(), v.device.clone())).collect();
        let ws = status::health(&self.store, &status::HealthOptions { online: devs, ..Default::default() });
        Response::json(&json!({"warnings": ws, "smart": status::smart_available(), "cards": self.cards()}))
    }

    /// Connected camera cards (a DCIM folder at the top).
    fn cards(&self) -> Vec<serde_json::Value> {
        let st = self.lock();
        let mut out = Vec::new();
        let mut seen = std::collections::HashSet::new();
        let mut add = |mount: &str, label: String| {
            if !seen.contains(mount) && Path::new(mount).join("DCIM").is_dir() {
                seen.insert(mount.to_string());
                out.push(json!({"path": mount, "label": label}));
            }
        };
        for v in &st.unknown {
            add(&v.mount_point, v.display());
        }
        for (id, v) in &st.online {
            if let Some(d) = self.store.drive(id).filter(|d| d.folder.is_empty()) {
                add(&v.mount_point, d.label);
            }
        }
        out
    }

    fn targets(&self, list: &[TargetReq]) -> anyhow::Result<Vec<Target>> {
        let roots = ops::connected_roots(&self.store)?;
        list.iter()
            .map(|t| {
                let root = roots.get(&t.drive).ok_or_else(|| anyhow::anyhow!("a target drive is not connected"))?;
                Ok(Target { drive_id: t.drive.clone(), root: root.clone(), folder: t.folder.clone() })
            })
            .collect()
    }

    pub(super) fn offload(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "Source")]
            source: String,
            #[serde(alias = "Pattern")]
            pattern: String,
            #[serde(alias = "All")]
            all: bool,
            #[serde(alias = "Targets")]
            targets: Vec<TargetReq>,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let src = match drives::expand_path(&req.source) {
            Ok(p) => p,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        let ts = match self.targets(&req.targets) {
            Ok(t) => t,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        let rep = offload(&self.store, &src, &ts, OffloadOptions { pattern: req.pattern, all: req.all, progress: None });
        for t in &ts {
            self.invalidate(&t.drive_id);
        }
        let mut rep = match rep {
            Ok(r) => r,
            Err(e) => return Response::fail(422, &e.to_string()),
        };
        let mut problems = Vec::new();
        for f in rep.files.iter().flatten() {
            for (i, st) in f.status.iter().enumerate() {
                if st != "copied" && st != "already there" && problems.len() < 100 {
                    let id = &rep.targets[i.min(rep.targets.len() - 1)].drive_id;
                    let lbl = self.store.drive(id).map(|d| d.label).unwrap_or_else(|| id.clone());
                    problems.push(format!("{} → {lbl}: {st}", f.rel));
                }
            }
        }
        let safe = rep.safe_everywhere() && ts.len() >= 2;
        self.fire(
            "offload-done",
            json!({"source": rep.source, "copied": rep.copied, "present": rep.present, "failed": rep.failed, "safe": safe}),
        );
        rep.files = None; // the list can be long; the problems are above
        Response::json(
            &json!({"report": rep, "safe": safe, "problems": if problems.is_empty() { serde_json::Value::Null } else { problems.into() }}),
        )
    }

    fn home_unique(&self, all: bool) -> anyhow::Result<Unique> {
        let home = drives::home_dir()?;
        let hd = home_entry(&self.store, &home)
            .ok_or_else(|| anyhow::anyhow!("your home folder isn't catalogued yet: add “This computer – home folder” first"))?;
        select(&self.store, &hd, &SelectOptions { all, ..Default::default() })
    }

    pub(super) fn reinstall_check(&self, r: &Request) -> Response {
        let u = match self.home_unique(r.q("all") == "1") {
            Ok(u) => u,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        let cats: std::collections::BTreeMap<&str, &str> = kb::CATEGORIES.iter().copied().collect();
        Response::json(&json!({"unique": u, "categories": cats, "formats": FORMATS}))
    }

    pub(super) fn reinstall_apps(&self, r: &Request) -> Response {
        let u = match self.home_unique(r.q("all") == "1") {
            Ok(u) => u,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        let u = appsreport::with_apps(&self.store, u, crate::apps::list(), "");
        let (before, after) = crate::apps::scripts(&u.apps);
        let groups: std::collections::BTreeMap<String, &str> =
            u.apps.iter().enumerate().map(|(i, a)| (i.to_string(), appsreport::group(a))).collect();
        Response::json(&json!({"apps": u.apps, "groups": groups, "scriptBefore": before, "scriptAfter": after}))
    }

    pub(super) fn reinstall_backup(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "Drive")]
            drive: String,
            #[serde(alias = "Folder")]
            folder: String,
            #[serde(alias = "Password")]
            password: String,
            #[serde(alias = "Remote")]
            remote: String,
            #[serde(alias = "Format")]
            format: String,
            #[serde(alias = "All")]
            all: bool,
        }
        let mut req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let u = match self.home_unique(req.all) {
            Ok(u) => u,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        let u = appsreport::with_apps(&self.store, u, crate::apps::list(), "");
        if req.format.is_empty() || req.format == FORMAT_FOLDER {
            req.format = if !req.remote.is_empty() || !req.password.is_empty() { FORMAT_VAULT.into() } else { FORMAT_FOLDER.into() };
        }
        if req.format != FORMAT_FOLDER {
            return self.reinstall_archive(&u, &req.drive, &req.folder, &req.password, &req.remote, &req.format);
        }
        if req.drive == u.drive_id {
            return Response::fail(409, "choose another drive: a backup on the computer's own disk is lost with the reinstall");
        }
        let ts = match self.targets(&[TargetReq { drive: req.drive.clone(), folder: req.folder.clone() }]) {
            Ok(t) => t,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        let res = backup_unique(&self.store, &u, &ts[0], None);
        self.invalidate(&req.drive);
        match res {
            Ok(res) => Response::json(&res),
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    fn reinstall_archive(&self, u: &Unique, drive: &str, folder: &str, password: &str, remote: &str, format: &str) -> Response {
        if format == FORMAT_VAULT && password.chars().count() < 8 {
            return Response::fail(400, "use a password of at least 8 characters");
        }
        let dir = if remote.is_empty() {
            if drive == u.drive_id {
                return Response::fail(409, "choose another drive: a backup on the computer's own disk is lost with the reinstall");
            }
            match self.targets(&[TargetReq { drive: drive.into(), folder: folder.into() }]) {
                Ok(ts) => ts[0].root.join(&ts[0].folder),
                Err(e) => return Response::fail(409, &e.to_string()),
            }
        } else {
            if crate::publish::rclone_path().is_none() {
                return Response::fail(409, "rclone is not installed: get it from rclone.org and run “rclone config” once");
            }
            match dirs::cache_dir() {
                Some(c) => c.join("drive-atlas").join("outgoing"),
                None => return Response::fail(500, "no cache folder"),
            }
        };
        let res = match archive::backup_archive(u, &dir, format, password, None) {
            Ok(r) => r,
            Err(e) => return Response::fail(422, &e.to_string()),
        };
        let mut out = json!({"file": res.file, "files": res.files, "bytes": res.bytes, "failed": res.failed,
            "errors": if res.errors.is_empty() { serde_json::Value::Null } else { res.errors.clone().into() }});
        if !remote.is_empty() {
            if let Err((e, _)) = crate::publish::rclone_quiet(&res.file, remote) {
                return Response::fail(422, &format!("upload failed (the encrypted file is still at {}): {e}", res.file.display()));
            }
            let _ = std::fs::remove_file(&res.file);
            out["uploaded"] = format!("{remote}/{}", res.file.file_name().unwrap_or_default().to_string_lossy()).into();
        }
        Response::json(&out)
    }

    pub(super) fn reinstall_restore(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default, rename_all = "camelCase")]
        struct Req {
            #[serde(alias = "Dir")]
            dir: String,
            #[serde(alias = "Password")]
            password: String,
            #[serde(alias = "To")]
            to: String,
            #[serde(alias = "Only")]
            only: Vec<String>,
            #[serde(alias = "AcceptEdited")]
            accept_edited: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let dir = match drives::expand_path(&req.dir) {
            Ok(d) => d,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        let home = match drives::home_dir() {
            Ok(h) => h,
            Err(e) => return Response::fail(500, &e.to_string()),
        };
        let mut opt = RestoreOptions { password: req.password, only: req.only, accept_edited: req.accept_edited, ..Default::default() };
        if !req.to.trim().is_empty() {
            match drives::expand_path(&req.to) {
                Ok(t) => opt.to = Some(t),
                Err(e) => return Response::fail(400, &e.to_string()),
            }
        }
        match archive::restore_any(&dir, &home, opt) {
            Ok(res) => Response::json(&res),
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    pub(super) fn backup_inspect(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "Path")]
            path: String,
            #[serde(alias = "Password")]
            password: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let p = match drives::expand_path(&req.path) {
            Ok(p) => p,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        match archive::inspect(&p, &req.password) {
            Err(e) if e.to_string() == NEED_PASSWORD => Response::json(&json!({"needPassword": true})),
            Err(e) => Response::fail(422, &e.to_string()),
            Ok(info) => Response::json(&info),
        }
    }

    pub(super) fn image(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "Action")]
            action: String,
            #[serde(alias = "Path")]
            path: String,
            #[serde(alias = "Device")]
            device: String,
            #[serde(alias = "Only")]
            only: Vec<String>,
            #[serde(alias = "Dry")]
            dry: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let p = drives::expand_path(&req.path).unwrap_or_default();
        match req.action.as_str() {
            "mount" => match image::mount_image(&p) {
                Ok(m) => {
                    let homes: Vec<_> = m.volumes.iter().flat_map(|v| image::find_homes(Path::new(v))).collect();
                    self.refresh(true);
                    Response::json(
                        &json!({"mounted": m, "homes": if homes.is_empty() { serde_json::Value::Null } else { serde_json::to_value(homes).unwrap_or_default() }}),
                    )
                }
                Err(e) => Response::fail(422, &e.to_string()),
            },
            "unmount" => match image::unmount_image(&image::Mounted { device: req.device, image: p, volumes: vec![] }) {
                Ok(()) => super::ok(),
                Err(e) => Response::fail(422, &e.to_string()),
            },
            "unpack" => match image::unpack(&p, p.parent().unwrap_or(Path::new("."))) {
                Ok(out) => Response::json(&json!({"image": out})),
                Err(e) => Response::fail(422, &e.to_string()),
            },
            "homes" => {
                let hs = image::find_homes(&p);
                Response::json(
                    &json!({"homes": if hs.is_empty() { serde_json::Value::Null } else { serde_json::to_value(hs).unwrap_or_default() }}),
                )
            }
            "import" => {
                let home = match drives::home_dir() {
                    Ok(h) => h,
                    Err(e) => return Response::fail(500, &e.to_string()),
                };
                match image::import_home(&p, &home, &req.only, req.dry, None) {
                    Ok(res) => Response::json(&res),
                    Err(e) => Response::fail(422, &e.to_string()),
                }
            }
            _ => Response::fail(400, "unknown action"),
        }
    }
}
