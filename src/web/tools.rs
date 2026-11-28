//! Clean-up, culling, drive health, publishing and "understand" pages.

use std::path::Path;
use std::sync::Arc;

use serde::Deserialize;
use serde_json::json;

use super::http::{Request, Response};
use super::{ext_of, ok, Server, SpeedRun};
use crate::catalog::has_thumb;
use crate::gotime::GoTime;
use crate::ops::{self, Plan};
use crate::{cull, diff, diskcheck, lrcat, media, opener, organize, publish, qr, similar, tidy, understand, versions};

fn err500(e: anyhow::Error) -> Response {
    Response::fail(500, &e.to_string())
}

fn folder_key(m: &tidy::Match) -> String {
    format!("{}|{}|{}|{}", m.a.drive_id, m.a.path, m.b.drive_id, m.b.path)
}

fn flat_key(f: &tidy::Flat) -> String {
    format!("{}|{}", f.drive_id, f.inner)
}

/// A JSON object with one more key.
fn with_key<T: serde::Serialize>(v: &T, key: String) -> serde_json::Value {
    let mut j = serde_json::to_value(v).unwrap_or_default();
    j["key"] = key.into();
    j
}

impl Server {
    pub(super) fn versions(self: &Arc<Self>, r: &Request) -> Response {
        let opt = versions::Options { online: self.online_set(), drive_id: r.q("d").into(), all_kinds: r.q("all") == "1" };
        match versions::find(&self.store, &opt) {
            Ok(f) => Response::json(&json!({"families": f})),
            Err(e) => err500(e),
        }
    }

    pub(super) fn folders(self: &Arc<Self>, r: &Request) -> Response {
        let opt = tidy::CompareOptions { online: self.online_set(), drive_id: r.q("d").into(), ..Default::default() };
        match tidy::compare(&self.store, &opt) {
            Ok(ms) => Response::json(&json!({"matches": ms.iter().map(|m| with_key(m, folder_key(m))).collect::<Vec<_>>()})),
            Err(e) => err500(e),
        }
    }

    pub(super) fn flatten(self: &Arc<Self>, r: &Request) -> Response {
        let opt = tidy::FlattenOptions { online: self.online_set(), drive_id: r.q("d").into() };
        match tidy::find_flatten(&self.store, &opt) {
            Ok(fl) => Response::json(&json!({"flats": fl.iter().map(|f| with_key(f, flat_key(f))).collect::<Vec<_>>()})),
            Err(e) => err500(e),
        }
    }

    pub(super) fn similar(self: &Arc<Self>, r: &Request) -> Response {
        let roots = match ops::connected_roots(&self.store) {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        let opt = similar::Options { threshold: r.q("t").parse().unwrap_or(0), roots, drive_id: r.q("d").into(), progress: None };
        match similar::find(&self.store, opt) {
            Ok(mut gs) => {
                self.clear_views(); // fingerprints were saved into the catalog
                gs.truncate(300);
                Response::json(&json!({"groups": gs}))
            }
            Err(e) => err500(e),
        }
    }

    pub(super) fn pairs(&self, r: &Request) -> Response {
        match similar::pairs(&self.store, r.q("d")) {
            Ok(pf) => Response::json(&json!({"folders": pf})),
            Err(e) => err500(e),
        }
    }

    pub(super) fn diff(self: &Arc<Self>, r: &Request) -> Response {
        let resolve = |id: &str, p: &str| match self.store.drive(id) {
            None => Err(anyhow::anyhow!("unknown drive")),
            Some(d) => self.abs_path(&d, p),
        };
        let a = match resolve(r.q("da"), r.q("pa")) {
            Ok(p) => p,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        let b = match resolve(r.q("db"), r.q("pb")) {
            Ok(p) => p,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        match diff::files(&a, &b) {
            Ok(mut res) => {
                res.lines.truncate(3000);
                Response::json(&res)
            }
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    fn plan_json(&self, p: &Plan) -> serde_json::Value {
        let label = |id: &str| self.store.drive(id).map(|d| d.label).unwrap_or_else(|| id.to_string());
        let mut j = serde_json::to_value(p).unwrap_or_default();
        j["state"] = p.state().into();
        j["count"] = serde_json::to_value(p.counts()).unwrap_or_default();
        let lines: Vec<String> = p.steps.iter().map(|s| ops::describe(s, &label)).collect();
        j["lines"] = if lines.is_empty() { serde_json::Value::Null } else { lines.into() };
        j
    }

    pub(super) fn plans(&self) -> Response {
        match ops::list(&self.store) {
            Ok(ps) => Response::json(&json!({"plans": ps.iter().map(|p| self.plan_json(p)).collect::<Vec<_>>()})),
            Err(e) => err500(e),
        }
    }

    pub(super) fn plan_new(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            kind: String,
            key: String,
            mode: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let p: Option<Plan> = match req.kind.as_str() {
            "versions" => match versions::find(&self.store, &versions::Options { all_kinds: true, ..Default::default() }) {
                Ok(fams) => fams.iter().filter(|f| f.key == req.key).map(|f| versions::plan(f, &req.mode)).next_back(),
                Err(e) => return err500(e),
            },
            "merge" => match tidy::compare(&self.store, &tidy::CompareOptions { online: self.online_set(), ..Default::default() }) {
                Ok(ms) => ms.iter().filter(|m| folder_key(m) == req.key).map(|m| tidy::merge_plan(&self.store, m)).next_back(),
                Err(e) => return err500(e),
            },
            "flatten" => match tidy::find_flatten(&self.store, &tidy::FlattenOptions::default()) {
                Ok(fl) => fl.iter().filter(|f| flat_key(f) == req.key).map(|f| tidy::flatten_plan(&self.store, f)).next_back(),
                Err(e) => return err500(e),
            },
            _ => return Response::fail(400, "unknown kind"),
        };
        let Some(mut p) = p else { return Response::fail(404, "that suggestion is gone; search again") };
        if p.steps.is_empty() {
            return Response::fail(409, "nothing to do: the files are already where they belong");
        }
        if let Err(e) = ops::check(&p) {
            return Response::fail(409, &e.to_string());
        }
        if let Err(e) = ops::save(&self.store, &mut p) {
            return err500(e);
        }
        Response::json(&self.plan_json(&p))
    }

    pub(super) fn plan_action(self: &Arc<Self>, r: &Request, act: &str) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            id: String,
            dry: bool,
            force: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        if act == "rm" {
            return match ops::remove(&self.store, &req.id) {
                Ok(()) => ok(),
                Err(e) => Response::fail(409, &e.to_string()),
            };
        }
        let mut p = match ops::load(&self.store, &req.id) {
            Ok(p) => p,
            Err(e) => return Response::fail(404, &e.to_string()),
        };
        let busy = self.lock().scanning.as_ref().is_some_and(|s| !s.done);
        if busy && !req.dry {
            return Response::fail(409, "a scan is running; wait until it is finished");
        }
        if act == "apply" && !req.dry && !req.force {
            let cs = lrcat::conflicts(&self.store, &p);
            if !cs.is_empty() {
                return Response::json(&json!({"lightroom": lrcat::describe(&cs)}));
            }
        }
        let roots = match ops::connected_roots(&self.store) {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        let res = if act == "undo" { ops::undo(&self.store, &mut p, &roots) } else { ops::apply(&self.store, &mut p, &roots, req.dry) };
        if !req.dry {
            for st in &p.steps {
                self.invalidate(&st.drive);
                self.invalidate(st.target());
            }
        }
        let res = match res {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        if act == "apply" && !req.dry && res.done > 0 {
            self.fire(
                "plan-applied",
                json!({"plan": p.id, "kind": p.kind, "title": p.title, "done": res.done, "waiting": res.waiting, "failed": res.failed}),
            );
        }
        Response::json(&json!({"result": res, "plan": self.plan_json(&p)}))
    }

    pub(super) fn messy(self: &Arc<Self>, r: &Request) -> Response {
        let opt = organize::SuggestOptions { online: self.online_set(), drive_id: r.q("d").into(), ..Default::default() };
        match organize::messy(&self.store, &opt) {
            Ok(fs) => Response::json(&json!({"folders": fs})),
            Err(e) => err500(e),
        }
    }

    pub(super) fn organize(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            drive: String,
            folder: String,
            kind: String,
            template: String,
            #[serde(rename = "where")]
            place: String,
            recursive: bool,
            only: String,
            vars: std::collections::HashMap<String, String>,
            save: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let opt = organize::Options { recursive: req.recursive, filter: req.only, vars: req.vars };
        let p = if req.kind == "sort" {
            organize::sort_plan(&self.store, &req.drive, &req.folder, &req.template, &req.place, &opt)
        } else {
            organize::rename_plan(&self.store, &req.drive, &req.folder, &req.template, &opt)
        };
        let mut p = match p {
            Ok(p) => p,
            Err(e) => return Response::fail(422, &e.to_string()),
        };
        if req.save {
            if p.steps.is_empty() {
                return Response::fail(409, "nothing to do: every file already has that name or place");
            }
            if let Err(e) = ops::save(&self.store, &mut p) {
                return err500(e);
            }
        }
        Response::json(&self.plan_json(&p))
    }

    // ---------- culling ----------

    pub(super) fn preview(self: &Arc<Self>, r: &Request) -> Response {
        let Some(d) = self.drive_q(r) else { return Response::not_found() };
        let rel = r.q("p");
        let size = r.q("s").parse::<u32>().ok().filter(|s| (256..=2560).contains(s)).unwrap_or(1600);
        let ext = ext_of(rel);
        if let Ok(src) = self.abs_path(&d, rel) {
            if media::decodable(&ext) {
                if let Ok(t) = media::thumbnail(&src, &ext, size) {
                    return Response::new(200, "image/jpeg", t.jpeg).header("Cache-Control", "private, max-age=300");
                }
            }
        }
        let p = self.store.thumb_path(&d.id, rel);
        match std::fs::read(&p) {
            Ok(b) if has_thumb(&p) => Response::new(200, "image/jpeg", b),
            _ => Response::not_found(),
        }
    }

    pub(super) fn rate(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            d: String,
            p: String,
            rating: Option<i32>,
            label: Option<String>,
            session: String,
        }
        let mut req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let Some(d) = self.store.drive(&req.d) else { return Response::fail(404, "unknown drive") };
        // No root while the drive is unplugged: the sidecar is written later.
        let root = ops::connected_roots(&self.store).ok().and_then(|r| r.get(&d.id).cloned());
        if req.session.is_empty() {
            req.session = cull::new_session();
        }
        let c = cull::Change { rating: req.rating, label: req.label };
        match cull::set(&self.store, &d.id, &req.p, root.as_deref(), &req.session, &c) {
            Ok(res) => {
                self.invalidate(&d.id);
                Response::json(&res)
            }
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    pub(super) fn cull_undo(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            session: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        if req.session.is_empty() {
            return Response::fail(400, "bad request");
        }
        let roots = match ops::connected_roots(&self.store) {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        match cull::undo(&self.store, &req.session, &roots) {
            Ok(res) => {
                self.clear_views();
                Response::json(&res)
            }
            Err(e) => err500(e),
        }
    }

    pub(super) fn sync_pending(&self) {
        if let Ok(roots) = ops::connected_roots(&self.store) {
            let _ = cull::sync(&self.store, &roots);
        }
    }

    pub(super) fn lightroom(&self) -> Response {
        let roots = match ops::connected_roots(&self.store) {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        match lrcat::refresh(&self.store, &roots) {
            Ok(ks) => {
                let out: Vec<_> = ks
                    .iter()
                    .map(|k| {
                        json!({"Label": k.label, "Path": k.path, "Error": k.error,
                            "Folders": k.folders.as_ref().map_or(0, |f| f.len()), "Unmapped": k.unmapped.len()})
                    })
                    .collect();
                Response::json(&json!({"catalogs": out}))
            }
            Err(e) => err500(e),
        }
    }

    pub(super) fn labels(&self, r: &Request) -> Response {
        let ds = match r.q("d") {
            "" => self.store.drives().into_iter().filter(|d| d.folder.is_empty()).collect(),
            id => match self.store.drive(id) {
                Some(d) => vec![d],
                None => return Response::fail(404, "unknown drive"),
            },
        };
        let page = match qr::labels_html(&ds) {
            Ok(p) => p,
            Err(e) => return Response::fail(422, &e.to_string()),
        };
        if r.q("open") == "1" {
            let f = std::env::temp_dir().join(format!("drive-atlas-labels-{}.html", super::new_token()));
            let res = std::fs::write(&f, page).map_err(anyhow::Error::from).and_then(|_| opener::open(&f));
            return match res {
                Ok(()) => ok(),
                Err(e) => err500(e),
            };
        }
        Response::new(200, "text/html; charset=utf-8", page)
    }

    // ---------- drive health ----------

    pub(super) fn drive_health(&self, r: &Request) -> Response {
        let id = r.q("d");
        let Some(d) = self.store.drive(id) else { return Response::fail(404, "no such drive") };
        let rs = diskcheck::history(&self.store, id).unwrap_or_default();
        let (report, checking, speed, online) = {
            let mut st = self.lock();
            let report = self.latest_health_locked(&mut st, id);
            (report, st.checking.contains(id), st.speed.get(id).cloned(), st.online.contains_key(id))
        };
        let hist: Vec<diskcheck::Record> = rs
            .iter()
            .rev()
            .take(500)
            .map(|r| {
                let mut r = r.clone();
                r.items = Vec::new();
                r
            })
            .collect();
        Response::json(&json!({"drive": d, "online": online, "report": report, "checking": checking, "speed": speed,
            "history": hist, "stats": diskcheck::summarize_history(&rs), "smartctl": diskcheck::smartctl_installed()}))
    }

    pub(super) fn drive_check(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "D")]
            d: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        self.refresh(true);
        let v = self.lock().online.get(&req.d).cloned();
        let (Some(d), Some(v)) = (self.store.drive(&req.d), v) else { return Response::fail(409, "connect the drive first") };
        let rep = diskcheck::check(&self.store, &d, &v, Default::default());
        let _ = diskcheck::record_report(&self.store, &rep, &v);
        self.lock().health.insert(req.d.clone(), rep.clone());
        Response::json(&rep)
    }

    pub(super) fn speed_test(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "D")]
            d: String,
            #[serde(rename = "sizeMB", alias = "SizeMB", alias = "sizeMb")]
            size_mb: i64,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let size = if req.size_mb <= 0 || req.size_mb > 16384 { 256 } else { req.size_mb as u64 };
        self.refresh(true);
        let mut st = self.lock();
        let v = st.online.get(&req.d).cloned();
        let (Some(d), Some(v)) = (self.store.drive(&req.d), v) else { return Response::fail(409, "connect the drive first") };
        if !d.folder.is_empty() {
            return Response::fail(409, "a speed test is for drives, not folders");
        }
        if st.speed.get(&req.d).is_some_and(|r| r.running) {
            return Response::fail(409, "a speed test is already running on this drive");
        }
        st.speed.insert(
            req.d.clone(),
            SpeedRun { size_mb: size, running: true, phase: "write".into(), started: GoTime::now(), ..Default::default() },
        );
        drop(st);
        let (me, id) = (self.clone(), req.d.clone());
        std::thread::spawn(move || {
            let me2 = me.clone();
            let id2 = id.clone();
            let mut progress = move |phase: &str, done: f64| {
                if let Some(r) = me2.lock().speed.get_mut(&id2) {
                    r.phase = phase.into();
                    r.done = done;
                }
            };
            let res = diskcheck::speed_test(Path::new(&v.mount_point), v.free, size, &mut progress);
            if let Ok(sp) = &res {
                let rec = diskcheck::Record {
                    event: "speed".into(),
                    mount: v.mount_point.clone(),
                    speed: Some(sp.clone()),
                    ..Default::default()
                };
                let _ = diskcheck::append(&me.store, &id, rec);
            }
            let mut st = me.lock();
            if res.is_ok() {
                st.speed_known.insert(id.clone(), true);
            }
            if let Some(run) = st.speed.get_mut(&id) {
                run.running = false;
                match res {
                    Err(e) => run.error = e.to_string(),
                    Ok(sp) => {
                        run.verdict = Some(diskcheck::judge(&sp));
                        run.result = Some(sp);
                    }
                }
            }
        });
        Response::json(&json!({"started": true}))
    }

    // ---------- publishing ----------

    pub(super) fn presets(&self) -> Response {
        let rc = publish::rclone_path().is_some();
        Response::json(&json!({"presets": publish::PRESETS, "rclone": rc}))
    }

    pub(super) fn export(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Wm {
            file: String,
            position: String,
            size: u32,
            opacity: u32,
        }
        #[derive(Deserialize, Default)]
        #[serde(default, rename_all = "camelCase")]
        struct Req {
            drive: String,
            folder: String,
            target: String,
            preset: String,
            size: u32,
            quality: u8,
            format: String,
            watermark: Option<Wm>,
            keep_gps: bool,
            strip_all: bool,
            recursive: bool,
            only: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let Some(mut p) = publish::find_preset(&req.preset) else { return Response::fail(400, "unknown preset") };
        if req.size > 0 {
            p.long = req.size;
        }
        if req.quality > 0 {
            p.quality = req.quality;
        }
        if req.target.trim().is_empty() {
            return Response::fail(400, "choose a new folder for the copies");
        }
        let target = match crate::drives::expand_path(&req.target) {
            Ok(t) => t,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        let roots = match ops::connected_roots(&self.store) {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        let Some(root) = roots.get(&req.drive) else {
            return Response::fail(409, "that drive is not connected; exporting needs the original photos");
        };
        let watermark = match req.watermark.filter(|w| !w.file.trim().is_empty()) {
            None => None,
            Some(w) => match crate::drives::expand_path(&w.file) {
                Ok(f) => Some(publish::Watermark { file: f, position: w.position, size: w.size, opacity: w.opacity }),
                Err(e) => return Response::fail(400, &e.to_string()),
            },
        };
        let opt = publish::Options {
            preset: p,
            format: req.format,
            watermark,
            keep_gps: req.keep_gps,
            strip_all: req.strip_all,
            recursive: req.recursive,
            filter: req.only,
            progress: None,
        };
        match publish::export(&self.store, &req.drive, root, &req.folder, &target, &opt) {
            Ok(res) => Response::json(&res),
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    pub(super) fn publish_wp(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            dir: String,
            site: String,
            user: String,
            password: String,
            status: String,
            title: String,
            category: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let dir = match crate::drives::expand_path(&req.dir) {
            Ok(d) => d,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        let res = match publish::from_dir(&dir) {
            Ok(r) => r,
            Err(e) => return Response::fail(422, &e.to_string()),
        };
        let wp = publish::WordPress { site: req.site.trim().into(), user: req.user.trim().into(), password: req.password };
        let name = match wp.check() {
            Ok(n) => n,
            Err(e) => return Response::fail(422, &e.to_string()),
        };
        let opt = publish::UploadOptions { status: req.status, title: req.title, category: req.category, progress: None };
        match wp.publish(&res, &opt) {
            Ok(gs) => Response::json(&json!({"user": name, "galleries": gs})),
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    pub(super) fn publish_rclone(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            dir: String,
            remote: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let dir = match crate::drives::expand_path(&req.dir) {
            Ok(d) => d,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        match publish::rclone_quiet(&dir, req.remote.trim()) {
            Ok(out) => Response::json(&json!({"output": tail(&out, 4000)})),
            Err((e, out)) => Response::fail(422, format!("{e}\n{}", tail(&out, 2000)).trim()),
        }
    }

    // ---------- understand ----------

    pub(super) fn understand_info(&self) -> Response {
        let mut o = understand::Ollama::default();
        let mut info = json!({});
        match o.available() {
            Ok(m) => info["model"] = m.into(),
            Err(e) => {
                info["model"] = "".into();
                info["modelError"] = e.to_string().into();
            }
        }
        let mut ws = understand::words(&self.store);
        ws.truncate(40);
        info["words"] = serde_json::to_value(ws).unwrap_or_default();
        if let Ok(d) = understand::desktop_index_dir() {
            info["indexDir"] = d.to_string_lossy().into_owned().into();
        }
        Response::json(&info)
    }

    pub(super) fn understand(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            ai: bool,
            limit: usize,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let roots = match ops::connected_roots(&self.store) {
            Ok(r) => r,
            Err(e) => return err500(e),
        };
        let opt = understand::Options { roots, limit: req.limit, model: req.ai.then(understand::Ollama::default), ..Default::default() };
        match understand::run(&self.store, opt) {
            Ok(res) => {
                self.clear_views();
                Response::json(&res)
            }
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }

    pub(super) fn desktop_index(&self) -> Response {
        match understand::write_desktop_index(&self.store, None) {
            Ok(res) => Response::json(&res),
            Err(e) => Response::fail(422, &e.to_string()),
        }
    }
}

fn tail(s: &str, n: usize) -> String {
    if s.len() > n {
        let mut i = s.len() - n;
        while !s.is_char_boundary(i) {
            i += 1;
        }
        format!("…{}", &s[i..])
    } else {
        s.to_string()
    }
}
