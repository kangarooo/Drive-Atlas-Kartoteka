//! The graphical interface: a small web server on this computer only
//! (127.0.0.1) showing ui/index.html, in an app window or the browser.
//! The same pages and API as the Go version.

pub mod http;
mod protect;
mod tools;

use std::collections::{HashMap, HashSet};
use std::net::TcpListener;
use std::path::{Component, Path, PathBuf};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};

use crate::catalog::{has_thumb, Drive, Entry, Store};
use crate::diskcheck::{self, Report};
use crate::drives::{self, Volume};
use crate::gotime::GoTime;
use crate::{media, opener, plugins, query, scan};
use http::{Request, Response};

pub const INDEX_HTML: &str = include_str!("../../ui/index.html");

#[derive(Clone, Default)]
pub struct Options {
    /// Listen address, default 127.0.0.1:0 (a free port).
    pub addr: String,
    /// Open the window (or browser) once the server is up.
    pub open_browser: bool,
    /// Stop once no window has been open for a while.
    pub auto_quit: bool,
    pub version: String,
    /// Pages shown in Drive Atlas's own window (no token needed).
    pub embedded: bool,
    pub quiet: bool,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct ScanState {
    #[serde(rename = "driveId")]
    drive_id: String,
    label: String,
    phase: String,
    files: i64,
    bytes: i64,
    thumbs: i64,
    total: i64,
    done: bool,
    message: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    error: String,
    auto: bool,
    /// The file being read now.
    path: String,
    /// Done so far, when it can be told (null: unknown).
    percent: Option<u8>,
    #[serde(rename = "filesPerSec")]
    files_per_sec: f64,
    #[serde(rename = "mbPerSec")]
    mb_per_sec: f64,
    /// Bytes the scan reads in all, about.
    estimate: Option<u64>,
    seconds: f64,
}

#[derive(Default, Clone, Copy, Serialize)]
struct Agg {
    files: usize,
    bytes: i64,
}

#[derive(Default)]
struct View {
    children: HashMap<String, Vec<Entry>>,
    agg: HashMap<String, Agg>,
}

#[derive(Clone, Debug, Default, Serialize)]
struct SpeedRun {
    #[serde(rename = "sizeMB")]
    size_mb: u64,
    phase: String,
    done: f64,
    running: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    result: Option<diskcheck::Speed>,
    #[serde(skip_serializing_if = "Option::is_none")]
    verdict: Option<diskcheck::Item>,
    #[serde(skip_serializing_if = "String::is_empty")]
    error: String,
    started: GoTime,
}

type CopyIndex = HashMap<String, Vec<(String, String)>>;

struct State {
    online: HashMap<String, Volume>,
    unknown: Vec<Volume>,
    polled: Option<Instant>,
    views: HashMap<String, Arc<View>>,
    copies: Option<Arc<CopyIndex>>,
    scanning: Option<ScanState>,
    last_ping: Instant,
    seen_window: bool,
    prev_online: Option<HashSet<String>>,
    queue: Vec<String>,
    health: HashMap<String, Report>,
    checking: HashSet<String>,
    connected: HashMap<String, GoTime>,
    speed: HashMap<String, SpeedRun>,
    /// Drives whose speed has been measured (from their health history).
    speed_known: HashMap<String, bool>,
}

pub struct Server {
    store: Arc<Store>,
    token: String,
    opt: Options,
    host: String,
    st: Mutex<State>,
}

#[derive(Serialize, Deserialize)]
struct InstanceFile {
    url: String,
    token: String,
    pid: u32,
}

fn new_token() -> String {
    let mut b = [0u8; 16];
    let _ = getrandom::fill(&mut b);
    hex::encode(b)
}

impl Server {
    pub fn new(store: Arc<Store>, opt: Options, host: String) -> Arc<Server> {
        let st = State {
            online: HashMap::new(),
            unknown: Vec::new(),
            polled: None,
            views: HashMap::new(),
            copies: None,
            scanning: None,
            last_ping: Instant::now(),
            seen_window: false,
            prev_online: None,
            queue: Vec::new(),
            health: HashMap::new(),
            checking: HashSet::new(),
            connected: HashMap::new(),
            speed: HashMap::new(),
            speed_known: HashMap::new(),
        };
        Arc::new(Server { store, token: new_token(), opt, host, st: Mutex::new(st) })
    }

    fn lock(&self) -> MutexGuard<'_, State> {
        self.st.lock().unwrap_or_else(|e| e.into_inner())
    }

    fn logf(&self, s: &str) {
        if !self.opt.quiet {
            print!("{s}");
        }
    }

    pub fn token(&self) -> &str {
        &self.token
    }

    /// Answers one request (also used directly by the app window).
    pub fn handle(self: &Arc<Self>, r: &Request) -> Response {
        if !r.path.starts_with("/api/") {
            return self.index(r);
        }
        if !self.opt.embedded {
            if r.header("host") != self.host {
                return Response::text(403, "forbidden");
            }
            let mut tok = r.header("x-drive-atlas-token");
            if tok.is_empty() && r.method == "GET" {
                tok = r.cookie("drive-atlas").unwrap_or(""); // <img> requests carry the cookie only
            }
            if tok != self.token {
                return Response::text(403, "forbidden");
            }
        }
        let res = self.route(r);
        res.header("Cache-Control", "no-store")
    }

    fn route(self: &Arc<Self>, r: &Request) -> Response {
        let get = r.method == "GET" || r.method == "HEAD";
        let post = r.method == "POST";
        macro_rules! on {
            ($m:expr, $f:expr) => {
                if $m {
                    $f
                } else {
                    Response::text(405, "Method Not Allowed")
                }
            };
        }
        match r.path.as_str() {
            "/api/ping" => on!(get, self.ping()),
            "/api/drives" => on!(get, self.drives_json()),
            "/api/ls" => on!(get, self.ls(r)),
            "/api/search" => on!(get, self.search(r)),
            "/api/thumb" => on!(get, self.thumb(r)),
            "/api/text" => on!(get, self.text(r)),
            "/api/copies" => on!(get, self.copies(r)),
            "/api/dupes" => on!(get, self.dupes(r)),
            "/api/open" => on!(post, self.open(r)),
            "/api/scan" => on!(post, self.scan(r)),
            "/api/add" => on!(post, self.add(r)),
            "/api/drive" => on!(post, self.drive_edit(r)),
            "/api/drive/health" => on!(get, self.drive_health(r)),
            "/api/drive/health/check" => on!(post, self.drive_check(r)),
            "/api/drive/speedtest" => on!(post, self.speed_test(r)),
            "/api/refresh" => on!(post, self.refresh_now()),
            "/api/favorites" => on!(get, self.favorites()),
            "/api/favorite" => on!(post, self.favorite(r)),
            "/api/versions" => on!(get, self.versions(r)),
            "/api/folders" => on!(get, self.folders(r)),
            "/api/flatten" => on!(get, self.flatten(r)),
            "/api/similar" => on!(get, self.similar(r)),
            "/api/pairs" => on!(get, self.pairs(r)),
            "/api/diff" => on!(get, self.diff(r)),
            "/api/plans" => on!(get, self.plans()),
            "/api/plan/new" => on!(post, self.plan_new(r)),
            "/api/plan/apply" => on!(post, self.plan_action(r, "apply")),
            "/api/plan/undo" => on!(post, self.plan_action(r, "undo")),
            "/api/plan/rm" => on!(post, self.plan_action(r, "rm")),
            "/api/messy" => on!(get, self.messy(r)),
            "/api/organize" => on!(post, self.organize(r)),
            "/api/presets" => on!(get, self.presets()),
            "/api/export" => on!(post, self.export(r)),
            "/api/publish/wp" => on!(post, self.publish_wp(r)),
            "/api/publish/rclone" => on!(post, self.publish_rclone(r)),
            "/api/protect/status" => on!(get, self.protect_status(r)),
            "/api/protect/health" => on!(get, self.protect_health()),
            "/api/protect/offload" => on!(post, self.offload(r)),
            "/api/protect/reinstall" => on!(get, self.reinstall_check(r)),
            "/api/protect/reinstall/apps" => on!(get, self.reinstall_apps(r)),
            "/api/protect/reinstall/backup" => on!(post, self.reinstall_backup(r)),
            "/api/protect/reinstall/restore" => on!(post, self.reinstall_restore(r)),
            "/api/backup/inspect" => on!(post, self.backup_inspect(r)),
            "/api/image" => on!(post, self.image(r)),
            "/api/understand" if get => self.understand_info(),
            "/api/understand" => on!(post, self.understand(r)),
            "/api/desktop-index" => on!(post, self.desktop_index()),
            "/api/preview" => on!(get, self.preview(r)),
            "/api/rate" => on!(post, self.rate(r)),
            "/api/cull/undo" => on!(post, self.cull_undo(r)),
            "/api/lightroom" => on!(get, self.lightroom()),
            "/api/labels" => on!(get, self.labels(r)),
            "/api/openurl" => on!(post, self.open_url(r)),
            _ => Response::not_found(),
        }
    }

    fn index(&self, r: &Request) -> Response {
        if self.opt.embedded {
            if r.path != "/" && r.path != "/index.html" {
                return Response::not_found();
            }
            return self.page();
        }
        if r.header("host") != self.host {
            return Response::text(403, "forbidden");
        }
        if r.path != "/" {
            return Response::not_found();
        }
        let t = r.q("t");
        if !t.is_empty() {
            if t != self.token {
                return Response::text(403, "this link has expired – start Drive Atlas again");
            }
            return Response::new(302, "text/html; charset=utf-8", "<a href=\"/\">Found</a>.\n")
                .header("Set-Cookie", &format!("drive-atlas={}; Path=/; HttpOnly; SameSite=Strict", self.token))
                .header("Location", "/");
        }
        if r.cookie("drive-atlas") != Some(self.token.as_str()) {
            return Response::text(403, "open Drive Atlas from its app icon or `drive-atlas gui`");
        }
        self.page()
    }

    fn page(&self) -> Response {
        let page = INDEX_HTML.replacen("{{TOKEN}}", &self.token, 1).replacen("{{VERSION}}", &self.opt.version, 1).replacen(
            "{{EMBEDDED}}",
            if self.opt.embedded { "true" } else { "false" },
            1,
        );
        Response::new(200, "text/html; charset=utf-8", page).header("Cache-Control", "no-store").header(
            "Content-Security-Policy",
            "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'",
        )
    }

    // ---------- connected drives ----------

    fn refresh(self: &Arc<Self>, force: bool) {
        if !force && self.lock().polled.is_some_and(|t| t.elapsed() < Duration::from_secs(2)) {
            return;
        }
        let (online, matches) = drives::connected(&self.store).unwrap_or_default();
        drives::touch_connected(&self.store, &matches);
        let unknown: Vec<Volume> = matches.iter().filter(|m| m.drive.is_none()).map(|m| m.volume.clone()).collect();
        let mut st = self.lock();
        st.online = online.clone();
        st.unknown = unknown;
        st.polled = Some(Instant::now());
        let first = st.prev_online.is_none();
        let prev = st.prev_online.clone().unwrap_or_default();
        let now: HashSet<String> = online.keys().cloned().collect();
        for (id, v) in &online {
            if prev.contains(id) || first {
                continue;
            }
            self.start_check_locked(&mut st, id, v, true);
            self.enqueue_locked(&mut st, id); // plugged in again: bring its catalog up to date
            let me = self.clone();
            std::thread::spawn(move || me.sync_pending()); // and write ratings made while it was away
            if let Some(d) = self.store.drive(id) {
                let (home, ver) = (self.store.home.clone(), self.opt.version.clone());
                let payload = serde_json::json!({"drive": d.id, "label": d.label, "mount": v.mount_point});
                std::thread::spawn(move || plugins::fire(&home, &ver, "drive-connected", payload));
            }
        }
        for id in &now {
            st.connected.entry(id.clone()).or_insert_with(GoTime::now);
        }
        for id in prev.iter().filter(|id| !now.contains(*id)) {
            let since = st.connected.remove(id);
            let (store, id) = (self.store.clone(), id.clone());
            std::thread::spawn(move || diskcheck::on_disconnect(&store, &id, since));
        }
        if first {
            for (id, v) in &online {
                let stale = match self.latest_health_locked(&mut st, id) {
                    Some(r) => older_than(r.time.0, 24),
                    None => true,
                };
                if stale {
                    self.start_check_locked(&mut st, id, v, false);
                }
            }
        }
        st.prev_online = Some(now);
        if first {
            for d in self.store.drives() {
                let on = online.get(&d.id).is_some_and(|v| !v.mount_point.is_empty());
                let old = d.last_scan.0.is_some_and(|t| chrono::Local::now().signed_duration_since(t) > chrono::Duration::hours(6));
                if on && (old || d.scan_unfinished) {
                    self.enqueue_locked(&mut st, &d.id);
                }
            }
        }
        drop(st);
        self.start_queued();
    }

    fn enqueue_locked(&self, st: &mut State, id: &str) {
        let Some(d) = self.store.drive(id) else { return };
        if st.queue.iter().any(|q| q == id) {
            return;
        }
        // An interrupted scan always continues; otherwise only drives that sync by themselves.
        if !d.scan_unfinished && (d.no_auto_sync || d.last_scan.is_zero() || d.role == "system" || !d.folder.is_empty()) {
            return;
        }
        st.queue.push(id.into());
    }

    fn start_queued(self: &Arc<Self>) {
        loop {
            let (id, vol) = {
                let mut st = self.lock();
                if st.queue.is_empty() || st.scanning.as_ref().is_some_and(|s| !s.done) {
                    return;
                }
                let id = st.queue.remove(0);
                let vol = st.online.get(&id).cloned();
                (id, vol)
            };
            let (Some(vol), Some(d)) = (vol, self.store.drive(&id)) else { continue };
            if self.start_scan(&d, &vol, None).is_ok() {
                if let Some(s) = self.lock().scanning.as_mut() {
                    s.auto = true;
                }
            }
            return;
        }
    }

    fn mount(self: &Arc<Self>, id: &str) -> Option<Volume> {
        self.refresh(false);
        self.lock().online.get(id).cloned()
    }

    fn abs_path(self: &Arc<Self>, d: &Drive, rel: &str) -> Result<PathBuf> {
        let Some(vol) = self.mount(&d.id) else {
            let mut msg = format!("{} is not connected", d.label);
            if !d.location.is_empty() {
                msg += &format!(" (kept at: {})", d.location);
            }
            bail!(msg);
        };
        let rel = rel.trim_start_matches('/');
        if Path::new(rel).components().any(|c| matches!(c, Component::ParentDir)) || rel.contains("..") {
            bail!("bad path");
        }
        let root = Path::new(&vol.mount_point).join(&d.scan_root);
        Ok(if rel.is_empty() { root } else { root.join(rel) })
    }

    fn drive_q(&self, r: &Request) -> Option<Drive> {
        self.store.drive(r.q("d"))
    }

    fn view_of(&self, id: &str) -> Arc<View> {
        if let Some(v) = self.lock().views.get(id) {
            return v.clone();
        }
        let es = self.store.entries(id).unwrap_or_default();
        let mut v = View::default();
        let mut seen: HashSet<String> = es.iter().filter(|e| e.is_dir).map(|e| e.path.clone()).collect();
        for e in es.iter() {
            let parent = e.dir().to_string();
            v.children.entry(parent.clone()).or_default().push(e.clone());
            let mut p = parent.clone();
            while !p.is_empty() && !seen.contains(&p) {
                seen.insert(p.clone());
                let up = dir_of(&p);
                v.children.entry(up.clone()).or_default().push(Entry { path: p.clone(), is_dir: true, ..Default::default() });
                p = up;
            }
            if !e.is_dir {
                let mut p = parent;
                loop {
                    let g = v.agg.entry(p.clone()).or_default();
                    g.files += 1;
                    g.bytes += e.size;
                    if p.is_empty() {
                        break;
                    }
                    p = dir_of(&p);
                }
            }
        }
        for kids in v.children.values_mut() {
            kids.sort_by(|a, b| b.is_dir.cmp(&a.is_dir).then_with(|| a.name().to_lowercase().cmp(&b.name().to_lowercase())));
        }
        let v = Arc::new(v);
        self.lock().views.insert(id.into(), v.clone());
        v
    }

    fn invalidate(&self, id: &str) {
        let mut st = self.lock();
        st.views.remove(id);
        st.copies = None;
    }

    fn clear_views(&self) {
        self.lock().views.clear();
    }

    fn online_set(self: &Arc<Self>) -> HashMap<String, bool> {
        self.refresh(false);
        self.lock().online.keys().map(|k| (k.clone(), true)).collect()
    }

    fn fire(&self, event: &str, payload: serde_json::Value) {
        plugins::fire(&self.store.home, &self.opt.version, event, payload);
    }

    // ---------- handlers ----------

    fn ping(&self) -> Response {
        let mut st = self.lock();
        st.last_ping = Instant::now();
        st.seen_window = true;
        Response::json(&serde_json::json!({"ok": "yes", "version": self.opt.version}))
    }

    fn drives_json(self: &Arc<Self>) -> Response {
        {
            let mut st = self.lock();
            st.last_ping = Instant::now();
            st.seen_window = true;
        }
        self.refresh(false);
        let (online, unknown, scanning, queued) = {
            let st = self.lock();
            (st.online.clone(), st.unknown.clone(), st.scanning.clone(), st.queue.len())
        };
        let mut fav: HashMap<String, usize> = HashMap::new();
        for f in self.store.favorites() {
            *fav.entry(f.drive_id).or_default() += 1;
        }
        let mut out = Vec::new();
        for d in self.store.drives() {
            let v = online.get(&d.id);
            let mut j = serde_json::json!({
                "id": d.id, "label": d.label, "location": d.location, "notes": d.notes, "role": d.role,
                "online": v.is_some(), "mount": v.map(|v| v.mount_point.clone()).unwrap_or_default(),
                "fileCount": d.file_count, "totalBytes": d.total_bytes, "capacity": d.capacity,
                "free": v.map(|v| v.free).unwrap_or(d.free_bytes), "fsType": d.fs_type,
                "lastSeen": d.last_seen, "lastScan": d.last_scan, "hasMarker": d.has_marker, "scanRoot": d.scan_root,
            });
            if !d.folder.is_empty() {
                j["folder"] = d.folder.clone().into();
            }
            j["hasCover"] = has_thumb(&self.store.folder_cover_path(&d.id, "")).into();
            j["thumbMode"] = d.thumb_mode.clone().into();
            j["autoSync"] = (!d.no_auto_sync).into();
            j["favorites"] = fav.get(&d.id).copied().unwrap_or(0).into();
            j["scanUnfinished"] = d.scan_unfinished.into();
            let mut st = self.lock();
            if d.folder.is_empty() {
                j["hasSpeed"] = self.has_speed_locked(&mut st, &d.id).into();
            }
            let latest = self.latest_health_locked(&mut st, &d.id);
            let checking = st.checking.contains(&d.id);
            if latest.is_some() || checking {
                let r = latest.unwrap_or_default();
                let mut h = serde_json::json!({"level": r.level, "summary": r.summary, "time": r.time});
                if checking {
                    h["checking"] = true.into();
                }
                j["health"] = h;
            }
            out.push(j);
        }
        out.sort_by_key(|j| !j["online"].as_bool().unwrap_or(false));
        let mut vols = Vec::new();
        if let Ok(home) = drives::home_dir() {
            if !drives::home_catalogued(&self.store) {
                let hv = drives::folder_volume(&home.to_string_lossy());
                vols.push(serde_json::json!({"mount": "~", "label": "This computer – home folder", "capacity": hv.capacity,
                    "free": hv.free, "fsType": home.to_string_lossy(), "system": false, "removable": false, "home": true}));
            }
        }
        for v in unknown.iter().filter(|v| !drives::own_disk(v)) {
            vols.push(serde_json::json!({"mount": v.mount_point, "label": v.display(), "capacity": v.capacity, "free": v.free,
                "fsType": v.fs_type, "system": v.system, "removable": v.removable, "home": false}));
        }
        Response::json(&serde_json::json!({"drives": out, "volumes": vols, "scanning": scanning, "queued": queued,
            "version": self.opt.version, "catalog": self.store.home}))
    }

    fn entry_json(&self, d: &Drive, v: Option<&View>, e: &Entry, online: bool) -> serde_json::Value {
        let ext = e.ext();
        let mut j = serde_json::Map::new();
        j.insert("name".into(), e.name().into());
        j.insert("path".into(), e.path.clone().into());
        j.insert("dir".into(), e.is_dir.into());
        let (mut size, mut files) = (e.size, 0usize);
        let (kind, thumb);
        if e.is_dir {
            kind = "folder".to_string();
            if let Some(g) = v.and_then(|v| v.agg.get(&e.path)) {
                (files, size) = (g.files, g.bytes);
            } else if v.is_some() {
                size = 0;
            }
            thumb = has_thumb(&self.store.folder_cover_path(&d.id, &e.path));
        } else {
            kind = media::kind_of(&ext).as_str().to_string();
            thumb = e.thumb || has_thumb(&self.store.thumb_path(&d.id, &e.path)) || (online && media::decodable(&ext));
        }
        j.insert("size".into(), size.into());
        j.insert("mtime".into(), e.mod_time.into());
        if e.created != 0 {
            j.insert("created".into(), e.created.into());
        }
        if !ext.is_empty() {
            j.insert("ext".into(), ext.into());
        }
        if e.taken != 0 {
            j.insert("taken".into(), e.taken.into());
        }
        if !e.camera.is_empty() {
            j.insert("camera".into(), e.camera.clone().into());
        }
        let tags = e.tags.replace("~ai", "").trim().to_string();
        if !tags.is_empty() {
            j.insert("tags".into(), tags.into());
        }
        if e.rating != 0 {
            j.insert("rating".into(), e.rating.into());
        }
        if !e.label.is_empty() {
            j.insert("label".into(), e.label.clone().into());
        }
        j.insert("kind".into(), kind.into());
        if files != 0 {
            j.insert("files".into(), files.into());
        }
        j.insert("thumb".into(), thumb.into());
        serde_json::Value::Object(j)
    }

    fn fav_set(&self) -> HashSet<String> {
        self.store.favorites().into_iter().map(|f| format!("{}|{}", f.drive_id, f.path)).collect()
    }

    fn ls(self: &Arc<Self>, r: &Request) -> Response {
        let Some(d) = self.drive_q(r) else { return Response::fail(404, "unknown drive") };
        let dir = r.q("dir").trim_matches('/').to_string();
        let online = self.mount(&d.id).is_some();
        let v = self.view_of(&d.id);
        let favs = self.fav_set();
        let entries: Vec<serde_json::Value> = v
            .children
            .get(&dir)
            .map(|kids| {
                kids.iter()
                    .map(|e| {
                        let mut j = self.entry_json(&d, Some(&v), e, online);
                        if favs.contains(&format!("{}|{}", d.id, e.path)) {
                            j["fav"] = true.into();
                        }
                        j
                    })
                    .collect()
            })
            .unwrap_or_default();
        let summary = v.agg.get(&dir).copied().unwrap_or_default();
        Response::json(&serde_json::json!({"drive": d.id, "dir": dir, "online": online, "summary": summary, "entries": entries}))
    }

    fn search(self: &Arc<Self>, r: &Request) -> Response {
        let q = match query::parse(r.q("q")) {
            Ok(q) => q,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        if q.is_empty() {
            return Response::json(&serde_json::json!({"total": 0, "hits": []}));
        }
        let on = self.online_set();
        let limit = r.q("limit").parse::<usize>().ok().filter(|n| *n > 0 && *n <= 2000).unwrap_or(500);
        let (hits, total) = match query::run(&self.store, &q, &on, limit) {
            Ok(x) => x,
            Err(e) => return Response::fail(500, &e.to_string()),
        };
        let favs = self.fav_set();
        let out: Vec<serde_json::Value> = hits
            .iter()
            .map(|h| {
                let v = if h.entry.is_dir { Some(self.view_of(&h.drive.id)) } else { None };
                let e = self.entry_json(&h.drive, v.as_deref(), &h.entry, h.online);
                let mut j = serde_json::json!({"driveId": h.drive.id, "label": h.drive.label, "online": h.online});
                for (k, val) in e.as_object().unwrap() {
                    j[k] = val.clone();
                }
                if favs.contains(&format!("{}|{}", h.drive.id, h.entry.path)) {
                    j["fav"] = true.into();
                }
                j
            })
            .collect();
        Response::json(&serde_json::json!({"total": total, "hits": out}))
    }

    fn thumb(self: &Arc<Self>, r: &Request) -> Response {
        let Some(d) = self.drive_q(r) else { return Response::not_found() };
        let rel = r.q("p");
        let p = if r.q("dir") == "1" {
            self.store.folder_cover_path(&d.id, rel.trim_matches('/'))
        } else {
            let p = self.store.thumb_path(&d.id, rel);
            if !has_thumb(&p) {
                let ext = ext_of(rel);
                let Ok(src) = self.abs_path(&d, rel) else { return Response::not_found() };
                if !media::decodable(&ext) {
                    return Response::not_found();
                }
                let Ok(t) = media::thumbnail(&src, &ext, 320) else { return Response::not_found() };
                if let Some(dir) = p.parent() {
                    let _ = std::fs::create_dir_all(dir);
                }
                let _ = std::fs::write(&p, &t.jpeg);
            }
            p
        };
        match std::fs::read(&p) {
            Ok(b) if has_thumb(&p) => Response::new(200, "image/jpeg", b).header("Cache-Control", "private, max-age=600"),
            _ => Response::not_found(),
        }
    }

    fn text(self: &Arc<Self>, r: &Request) -> Response {
        const TEXT: &[&str] = &[
            "txt", "md", "csv", "json", "xml", "yml", "yaml", "toml", "ini", "log", "go", "py", "js", "ts", "php", "html", "htm", "css",
            "sh", "srt", "xmp", "conf",
        ];
        let Some(d) = self.drive_q(r) else { return Response::fail(404, "unknown drive") };
        let rel = r.q("p");
        if !TEXT.contains(&ext_of(rel).as_str()) {
            return Response::fail(400, "not a text file");
        }
        let src = match self.abs_path(&d, rel) {
            Ok(p) => p,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        use std::io::Read;
        let mut f = match std::fs::File::open(&src) {
            Ok(f) => f,
            Err(e) => return Response::fail(404, &format!("open {}: {}", src.display(), crate::format::io_error(&e))),
        };
        let mut buf = vec![0u8; 8192];
        let n = f.read(&mut buf).unwrap_or(0);
        let text: String = String::from_utf8_lossy(&buf[..n]).replace('\u{FFFD}', "?");
        Response::json(&serde_json::json!({"text": text}))
    }

    fn copies(self: &Arc<Self>, r: &Request) -> Response {
        let Some(d) = self.drive_q(r) else { return Response::fail(404, "unknown drive") };
        let rel = r.q("p");
        let es = self.store.entries(&d.id).unwrap_or_default();
        let key = es
            .iter()
            .filter(|e| e.path == rel && !e.is_dir)
            .map(|e| if e.hash.is_empty() { e.quick_hash.clone() } else { e.hash.clone() })
            .next_back()
            .unwrap_or_default();
        if key.is_empty() {
            return Response::json(&serde_json::json!({"known": false, "copies": []}));
        }
        let idx = self.lock().copies.clone();
        let idx = idx.unwrap_or_else(|| {
            let mut m: CopyIndex = HashMap::new();
            for dd in self.store.drives() {
                for e in self.store.entries(&dd.id).unwrap_or_default().iter().filter(|e| !e.is_dir) {
                    if !e.hash.is_empty() {
                        m.entry(e.hash.clone()).or_default().push((dd.id.clone(), e.path.clone()));
                    }
                    if !e.quick_hash.is_empty() {
                        m.entry(e.quick_hash.clone()).or_default().push((dd.id.clone(), e.path.clone()));
                    }
                }
            }
            let m = Arc::new(m);
            self.lock().copies = Some(m.clone());
            m
        });
        let online = self.lock().online.clone();
        let out: Vec<serde_json::Value> = idx
            .get(&key)
            .into_iter()
            .flatten()
            .filter(|(dr, p)| !(dr == &d.id && p == rel))
            .map(|(dr, p)| {
                let label = self.store.drive(dr).map(|x| x.label).unwrap_or_else(|| dr.clone());
                serde_json::json!({"driveId": dr, "label": label, "online": online.contains_key(dr), "path": p})
            })
            .collect();
        Response::json(&serde_json::json!({"known": true, "copies": out}))
    }

    fn dupes(self: &Arc<Self>, r: &Request) -> Response {
        let min = match r.q("min") {
            "" => 1 << 10,
            v => query::parse_size(v).unwrap_or(1 << 10),
        };
        self.refresh(true);
        let mounts: HashMap<String, PathBuf> =
            self.lock().online.iter().map(|(id, v)| (id.clone(), PathBuf::from(&v.mount_point))).collect();
        let groups = match crate::dupes::find(&self.store, crate::dupes::Options { min_size: min, online: mounts, ..Default::default() }) {
            Ok(g) => g,
            Err(e) => return Response::fail(500, &e.to_string()),
        };
        self.lock().copies = None;
        let labels: HashMap<String, String> = self.store.drives().into_iter().map(|d| (d.id, d.label)).collect();
        let mut wasted = 0i64;
        let mut out = Vec::new();
        for (i, g) in groups.iter().enumerate() {
            wasted += g.wasted();
            if i >= 500 {
                continue;
            }
            let members: Vec<serde_json::Value> = g
                .members
                .iter()
                .map(|m| serde_json::json!({"driveId": m.drive_id, "label": labels.get(&m.drive_id).cloned().unwrap_or_default(), "path": m.path, "online": m.online}))
                .collect();
            let name = g.members[0].path.rsplit('/').next().unwrap_or("").to_string();
            out.push(serde_json::json!({"name": name, "size": g.size, "exact": g.exact, "wasted": g.wasted(), "members": members}));
        }
        Response::json(&serde_json::json!({"groups": out, "count": groups.len(), "wasted": wasted}))
    }

    fn open(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize)]
        struct Req {
            #[serde(default)]
            d: String,
            #[serde(default)]
            p: String,
            #[serde(default)]
            reveal: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let Some(d) = self.store.drive(&req.d) else { return Response::fail(404, "unknown drive") };
        let p = match self.abs_path(&d, &req.p) {
            Ok(p) => p,
            Err(e) => return Response::fail(409, &e.to_string()),
        };
        if !p.exists() {
            return Response::fail(404, "not found on the drive any more – rescan it");
        }
        let res = if req.reveal { opener::reveal(&p, p.parent().unwrap_or(&p)) } else { opener::open(&p) };
        match res {
            Ok(()) => ok(),
            Err(e) => Response::fail(500, &e.to_string()),
        }
    }

    fn start_scan(self: &Arc<Self>, d: &Drive, vol: &Volume, thumbs: Option<scan::ThumbMode>) -> Result<()> {
        self.start_scan_with(d, vol, thumbs, false)
    }

    /// Scans a drive in the background; `speed_first` measures its speed before (a new drive).
    fn start_scan_with(self: &Arc<Self>, d: &Drive, vol: &Volume, thumbs: Option<scan::ThumbMode>, speed_first: bool) -> Result<()> {
        {
            let mut st = self.lock();
            if let Some(s) = st.scanning.as_ref().filter(|s| !s.done) {
                bail!("a scan is already running: {}", s.label);
            }
            st.scanning = Some(ScanState { drive_id: d.id.clone(), label: d.label.clone(), phase: "walk".into(), ..Default::default() });
        }
        let (me, d, mount, free) = (self.clone(), d.clone(), vol.mount_point.clone(), vol.free);
        std::thread::spawn(move || {
            if speed_first {
                me.speed_before_scan(&d, &mount, free);
            }
            let me2 = me.clone();
            let mut progress = move |p: &scan::Progress| {
                if let Some(s) = me2.lock().scanning.as_mut() {
                    let (fps, mbs) = p.speed();
                    s.phase = p.phase.into();
                    s.files = p.files as i64;
                    s.bytes = p.bytes as i64;
                    s.thumbs = p.thumbs as i64;
                    s.total = p.thumbs_total as i64;
                    s.path = p.path.clone();
                    s.percent = p.percent();
                    s.estimate = p.estimate;
                    s.seconds = p.elapsed.as_secs_f64();
                    if p.phase == "walk" {
                        (s.files_per_sec, s.mb_per_sec) = (fps, mbs);
                    }
                }
            };
            let opt = scan::Options { thumbs, progress: Some(&mut progress), ..Default::default() };
            let res = scan::scan_drive(&me.store, &d, Path::new(&mount), &d.scan_root, opt);
            me.invalidate(&d.id);
            {
                let mut st = me.lock();
                if let Some(s) = st.scanning.as_mut() {
                    s.done = true;
                    match &res {
                        Err(e) => {
                            s.error = e.to_string();
                            s.message = format!("Scan of {} failed: {e}", d.label);
                        }
                        Ok(r) => {
                            s.files = r.files as i64;
                            s.bytes = r.bytes as i64;
                            s.message =
                                format!("{} scanned: {} files, {} folders in {}", d.label, r.files, r.dirs, go_duration(r.duration));
                            if r.errors > 0 {
                                s.message += &format!(" ({} could not be read)", r.errors);
                            }
                            if r.unfinished {
                                s.message += " – disconnected while previews were made: they continue next time";
                            }
                            if s.auto {
                                s.message = format!("Synced {}", s.message);
                            }
                        }
                    }
                }
            }
            if let Ok(r) = &res {
                me.fire(
                    "scan-done",
                    serde_json::json!({"drive": d.id, "label": d.label, "files": r.files, "folders": r.dirs, "bytes": r.bytes}),
                );
            }
            me.start_queued();
        });
        Ok(())
    }

    /// The speed test of a new drive, shown as the first step of its scan.
    fn speed_before_scan(self: &Arc<Self>, d: &Drive, mount: &str, free: u64) {
        const SIZE_MB: u64 = 256;
        {
            let mut st = self.lock();
            if let Some(s) = st.scanning.as_mut() {
                s.phase = "speed".into();
            }
            st.speed.insert(
                d.id.clone(),
                SpeedRun { size_mb: SIZE_MB, running: true, phase: "write".into(), started: GoTime::now(), ..Default::default() },
            );
        }
        let me = self.clone();
        let id = d.id.clone();
        let mut progress = move |phase: &str, done: f64| {
            let mut st = me.lock();
            if let Some(s) = st.scanning.as_mut() {
                s.path = phase.into();
                s.percent = Some((done * 100.0).clamp(0.0, 99.0) as u8);
            }
            if let Some(r) = st.speed.get_mut(&id) {
                r.phase = phase.into();
                r.done = done;
            }
        };
        let res = diskcheck::speed_test(Path::new(mount), free, SIZE_MB, &mut progress);
        if let Ok(sp) = &res {
            let rec = diskcheck::Record { event: "speed".into(), mount: mount.into(), speed: Some(sp.clone()), ..Default::default() };
            let _ = diskcheck::append(&self.store, &d.id, rec);
        }
        let mut st = self.lock();
        st.speed_known.insert(d.id.clone(), res.is_ok());
        if let Some(run) = st.speed.get_mut(&d.id) {
            run.running = false;
            match res {
                Err(e) => run.error = e.to_string(),
                Ok(sp) => {
                    run.verdict = Some(diskcheck::judge(&sp));
                    run.result = Some(sp);
                }
            }
        }
        if let Some(s) = st.scanning.as_mut() {
            (s.phase, s.path, s.percent) = ("walk".into(), String::new(), None);
        }
    }

    /// Whether a drive's speed has ever been measured.
    fn has_speed_locked(&self, st: &mut State, id: &str) -> bool {
        if let Some(k) = st.speed_known.get(id) {
            return *k;
        }
        let k = diskcheck::history(&self.store, id).unwrap_or_default().iter().any(|r| r.speed.is_some());
        st.speed_known.insert(id.into(), k);
        k
    }

    fn scan(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize)]
        struct Req {
            #[serde(default)]
            d: String,
            #[serde(default)]
            thumbs: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let Some(d) = self.store.drive(&req.d) else { return Response::fail(404, "unknown drive") };
        self.refresh(true);
        let Some(vol) = self.mount(&d.id) else { return Response::fail(409, &format!("{} is not connected", d.label)) };
        match self.start_scan(&d, &vol, scan::ThumbMode::parse(&req.thumbs)) {
            Ok(()) => ok(),
            Err(e) => Response::fail(409, &e.to_string()),
        }
    }

    fn add(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default, rename_all = "camelCase")]
        struct Req {
            mount: String,
            label: String,
            location: String,
            no_marker: bool,
            thumbs: String,
            folder: String,
            /// Measure the drive's speed before scanning it.
            speed_test: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        self.refresh(true);
        let tm = scan::ThumbMode::parse(&req.thumbs).or(Some(scan::ThumbMode::Cover));
        if !req.folder.is_empty() || req.mount == "~" {
            let f = if req.folder.is_empty() { "~" } else { &req.folder };
            return self.add_folder(f, &req.label, &req.location, tm);
        }
        let vol = self.lock().unknown.iter().find(|v| v.mount_point == req.mount).cloned();
        let Some(vol) = vol else { return Response::fail(404, "that drive is no longer connected") };
        let (d, warn) = match drives::register(&self.store, &vol, req.label.trim(), req.no_marker) {
            Ok(x) => x,
            Err(e) => return Response::fail(500, &e.to_string()),
        };
        let mut warn = warn.unwrap_or_default();
        let loc = req.location.trim().to_string();
        if !loc.is_empty() {
            let _ = self.store.update_drive(&d.id, |dd| dd.location = loc);
        }
        self.refresh(true);
        let d = self.store.drive(&d.id).unwrap_or(d);
        if let Err(e) = self.start_scan_with(&d, &vol, tm, req.speed_test) {
            warn = format!("{warn} {e}").trim().to_string();
        }
        Response::json(&serde_json::json!({"id": d.id, "warning": warn}))
    }

    fn add_folder(self: &Arc<Self>, folder: &str, label: &str, location: &str, tm: Option<scan::ThumbMode>) -> Response {
        let mut label = label.trim();
        if label == "This computer – home folder" || label == "This computer" {
            label = "";
        }
        let d = match drives::add_folder(&self.store, folder, label) {
            Ok(d) => d,
            Err(e) => return Response::fail(400, &e.to_string()),
        };
        let loc = location.trim().to_string();
        if !loc.is_empty() {
            let _ = self.store.update_drive(&d.id, |dd| dd.location = loc);
        }
        self.clear_views();
        self.refresh(true);
        let d = self.store.drive(&d.id).unwrap_or(d);
        let warn = self.start_scan(&d, &drives::folder_volume(&d.folder), tm).err().map(|e| e.to_string()).unwrap_or_default();
        Response::json(&serde_json::json!({"id": d.id, "warning": warn}))
    }

    fn drive_edit(self: &Arc<Self>, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default, rename_all = "camelCase")]
        struct Req {
            d: String,
            label: Option<String>,
            location: Option<String>,
            notes: Option<String>,
            role: Option<String>,
            auto_sync: Option<bool>,
            /// Which previews to keep: none, cover, all, large (used by the next scan).
            thumb_mode: Option<String>,
            /// Delete the previews saved so far.
            delete_previews: bool,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        let Some(d) = self.store.drive(&req.d) else { return Response::fail(404, "unknown drive") };
        if let Some(tm) = req.thumb_mode.as_deref() {
            if scan::ThumbMode::parse(tm).is_none() {
                return Response::fail(400, "previews: none, cover, all or large");
            }
        }
        if req.delete_previews {
            if let Err(e) = delete_previews(&self.store, &d.id) {
                return Response::fail(500, &e.to_string());
            }
            self.invalidate(&d.id);
        }
        let res = self.store.update_drive(&d.id, |dd| {
            if let Some(tm) = &req.thumb_mode {
                dd.thumb_mode = tm.clone();
            }
            if let Some(l) = req.label.as_deref().map(str::trim).filter(|l| !l.is_empty()) {
                dd.label = l.into();
            }
            if let Some(v) = &req.location {
                dd.location = v.trim().into();
            }
            if let Some(v) = &req.notes {
                dd.notes = v.trim().into();
            }
            if let Some(v) = &req.role {
                dd.role = v.trim().into();
            }
            if let Some(v) = req.auto_sync {
                dd.no_auto_sync = !v;
            }
        });
        if let Err(e) = res {
            return Response::fail(500, &e.to_string());
        }
        if let (Some(l), Some(vol)) = (&req.label, self.mount(&d.id)) {
            if d.has_marker {
                if let Ok(mut m) = drives::read_marker(Path::new(&vol.mount_point)) {
                    if m.id == d.id {
                        m.label = l.trim().into();
                        let _ = drives::write_marker(Path::new(&vol.mount_point), m);
                    }
                }
            }
        }
        ok()
    }

    fn refresh_now(self: &Arc<Self>) -> Response {
        let _ = self.store.reload();
        self.refresh(true);
        ok()
    }

    fn favorites(self: &Arc<Self>) -> Response {
        self.refresh(false);
        let online = self.lock().online.clone();
        let mut out = Vec::new();
        for f in self.store.favorites() {
            let Some(d) = self.store.drive(&f.drive_id) else { continue };
            let on = online.contains_key(&d.id);
            let es = self.store.entries(&d.id).unwrap_or_default();
            let mut j = serde_json::json!({"driveId": d.id, "label": d.label, "online": on, "note": f.note, "missing": false});
            let e = match es.iter().find(|e| e.path == f.path) {
                None => {
                    j["missing"] = true.into();
                    let name = f.path.rsplit('/').next().unwrap_or("").to_string();
                    serde_json::json!({"name": name, "path": f.path, "dir": false, "size": 0, "mtime": 0, "kind": "other", "thumb": false})
                }
                Some(e) => {
                    let v = if e.is_dir { Some(self.view_of(&d.id)) } else { None };
                    self.entry_json(&d, v.as_deref(), e, on)
                }
            };
            for (k, val) in e.as_object().unwrap() {
                j[k] = val.clone();
            }
            j["fav"] = true.into();
            out.push(j);
        }
        Response::json(&serde_json::json!({"favorites": out}))
    }

    fn favorite(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            d: String,
            p: String,
            on: bool,
            note: String,
        }
        let req: Req = match r.json() {
            Ok(x) => x,
            Err(e) => return e,
        };
        if self.store.drive(&req.d).is_none() {
            return Response::fail(404, "unknown drive");
        }
        match self.store.set_favorite(&req.d, &req.p, req.note.trim(), req.on) {
            Ok(()) => ok(),
            Err(e) => Response::fail(500, &e.to_string()),
        }
    }

    fn open_url(&self, r: &Request) -> Response {
        #[derive(Deserialize, Default)]
        #[serde(default)]
        struct Req {
            #[serde(alias = "URL", alias = "Url")]
            url: String,
        }
        let req: Req = r.json().unwrap_or_default();
        if !(req.url.starts_with("https://") || req.url.starts_with("http://")) {
            return Response::fail(400, "only web addresses can be opened");
        }
        match opener::open_url(&req.url) {
            Ok(()) => ok(),
            Err(e) => Response::fail(500, &e.to_string()),
        }
    }

    // ---------- health of drives ----------

    fn latest_health_locked(&self, st: &mut State, id: &str) -> Option<Report> {
        if let Some(r) = st.health.get(id) {
            return Some(r.clone()).filter(|r| !r.level.is_empty());
        }
        let rs = diskcheck::history(&self.store, id).unwrap_or_default();
        let r = diskcheck::latest(&rs)
            .map(|rec| Report {
                drive_id: id.into(),
                time: rec.time,
                level: rec.level.clone(),
                summary: rec.summary.clone(),
                items: rec.items.clone(),
                smart: rec.smart.clone(),
                ..Default::default()
            })
            .unwrap_or_default();
        st.health.insert(id.into(), r.clone());
        Some(r).filter(|r| !r.level.is_empty())
    }

    fn start_check_locked(self: &Arc<Self>, st: &mut State, id: &str, v: &Volume, record: bool) {
        if st.checking.contains(id) {
            return;
        }
        let Some(d) = self.store.drive(id) else { return };
        if !record && (!d.folder.is_empty() || d.role == "system") {
            return;
        }
        st.checking.insert(id.into());
        let (me, v, id) = (self.clone(), v.clone(), id.to_string());
        std::thread::spawn(move || {
            let r = if record {
                diskcheck::on_connect(&me.store, &d, &v)
            } else if d.folder.is_empty() {
                let r = diskcheck::check(&me.store, &d, &v, Default::default());
                let _ = diskcheck::record_report(&me.store, &r, &v);
                Some(r)
            } else {
                None
            };
            {
                let mut st = me.lock();
                st.checking.remove(&id);
                if let Some(r) = &r {
                    st.health.insert(id.clone(), r.clone());
                }
            }
            if let Some(r) = r {
                me.fire("drive-checked", serde_json::json!({"drive": d.id, "label": d.label, "level": r.level, "summary": r.summary}));
            }
        });
    }
}

/// Never, or more than `hours` ago.
fn older_than(t: Option<chrono::DateTime<chrono::FixedOffset>>, hours: i64) -> bool {
    match t {
        None => true,
        Some(t) => chrono::Local::now().signed_duration_since(t) > chrono::Duration::hours(hours),
    }
}

/// Removes a drive's saved previews and covers from the catalog.
pub fn delete_previews(store: &Store, id: &str) -> Result<()> {
    let dir = store.home.join("thumbs").join(id);
    if dir.exists() {
        std::fs::remove_dir_all(&dir)?;
    }
    let es: Vec<Entry> = store
        .entries(id)?
        .iter()
        .cloned()
        .map(|mut e| {
            e.thumb = false;
            e
        })
        .collect();
    store.save_entries(id, es)
}

pub(crate) fn ok() -> Response {
    Response::json(&serde_json::json!({"ok": true}))
}

pub(crate) fn ext_of(p: &str) -> String {
    let name = p.rsplit('/').next().unwrap_or(p);
    name.rsplit_once('.').map(|(_, e)| e.to_lowercase()).unwrap_or_default()
}

fn dir_of(p: &str) -> String {
    p.rsplit_once('/').map(|(d, _)| d.to_string()).unwrap_or_default()
}

/// Like Go's Duration.Round(time.Second).String(): "3s", "1m5s", "1h0m2s".
pub(crate) fn go_duration(d: Duration) -> String {
    let s = d.as_secs_f64().round() as u64;
    match (s / 3600, (s % 3600) / 60, s % 60) {
        (0, 0, s) => format!("{s}s"),
        (0, m, s) => format!("{m}m{s}s"),
        (h, m, s) => format!("{h}h{m}m{s}s"),
    }
}

fn existing_instance(p: &Path) -> Option<String> {
    let inst: InstanceFile = serde_json::from_slice(&std::fs::read(p).ok()?).ok()?;
    if inst.url.is_empty() {
        return None;
    }
    let base = inst.url.split("/?").next()?.trim_start_matches("http://").to_string();
    let addr: std::net::SocketAddr = base.parse().ok()?;
    let mut s = std::net::TcpStream::connect_timeout(&addr, Duration::from_millis(1500)).ok()?;
    let _ = s.set_read_timeout(Some(Duration::from_millis(1500)));
    use std::io::{Read, Write};
    write!(s, "GET /api/ping HTTP/1.1\r\nHost: {base}\r\nX-Drive-Atlas-Token: {}\r\nConnection: close\r\n\r\n", inst.token).ok()?;
    let mut buf = [0u8; 64];
    let n = s.read(&mut buf).ok()?;
    String::from_utf8_lossy(&buf[..n]).starts_with("HTTP/1.1 200").then_some(inst.url)
}

fn notify(title: &str, body: &str) {
    if cfg!(target_os = "macos") {
        let _ = crate::hidecmd::command("osascript").args(["-e", &format!("display notification {body:?} with title {title:?}")]).status();
    } else if !cfg!(windows) && crate::diskcheck::on_path("notify-send") {
        let _ = crate::hidecmd::command("notify-send").args([title, body]).status();
    }
}

/// Starts the server and blocks until it is stopped. `on_ready` gets the
/// address with its one-time token (used by the app window).
pub fn run(store: Arc<Store>, mut opt: Options, on_ready: Option<Box<dyn FnOnce(String) + Send>>) -> Result<()> {
    if opt.addr.is_empty() {
        opt.addr = "127.0.0.1:0".into();
    }
    let inst_path = store.home.join("gui.json");
    if let Some(url) = existing_instance(&inst_path) {
        if !opt.quiet {
            println!("Drive Atlas is already running.");
        }
        if let Some(f) = on_ready {
            f(url);
            return Ok(());
        }
        if opt.open_browser {
            if let Err(e) = opener::open_app_window(&url) {
                println!("Could not open a browser ({e}).\nOpen this address in your browser:\n\n    {url}\n");
                notify("Drive Atlas is running", &format!("Open {url} in your browser"));
                return Ok(());
            }
        }
        if !opt.quiet {
            println!("Opened it in your browser: {url}");
        }
        return Ok(());
    }
    let ln = TcpListener::bind(&opt.addr)?;
    let host = ln.local_addr()?.to_string();
    let s = Server::new(store, opt.clone(), host.clone());
    let url = format!("http://{host}/?t={}", s.token);
    if let Ok(b) = serde_json::to_vec(&InstanceFile { url: url.clone(), token: s.token.clone(), pid: std::process::id() }) {
        let _ = std::fs::write(&inst_path, b);
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = std::fs::set_permissions(&inst_path, std::fs::Permissions::from_mode(0o600));
        }
    }
    s.logf(&format!("Drive Atlas is running at:\n\n    {url}\n\n"));
    if let Some(f) = on_ready {
        f(url.clone());
    } else if opt.open_browser {
        let (me, url) = (s.clone(), url.clone());
        std::thread::spawn(move || {
            std::thread::sleep(Duration::from_millis(150));
            me.logf("Opening it in your browser…\n");
            if let Err(e) = opener::open_app_window(&url) {
                me.logf(&format!("Could not open a browser automatically ({e}).\nCopy the address above into your browser.\n"));
                notify("Drive Atlas is running", &format!("Open {url} in your browser"));
            }
        });
    }
    if opt.auto_quit {
        s.logf("It stops by itself about a minute after you close its browser tab (or press Ctrl+C).\n");
        let (me, inst) = (s.clone(), inst_path.clone());
        std::thread::spawn(move || loop {
            std::thread::sleep(Duration::from_secs(10));
            let (idle, busy, seen) = {
                let st = me.lock();
                (st.last_ping.elapsed(), st.scanning.as_ref().is_some_and(|s| !s.done), st.seen_window)
            };
            let limit = if seen { Duration::from_secs(45) } else { Duration::from_secs(600) };
            if idle > limit && !busy {
                me.logf("No window open any more – stopping.\n");
                let _ = std::fs::remove_file(&inst);
                std::process::exit(0);
            }
        });
    } else {
        s.logf("Press Ctrl+C to stop.\n");
    }
    stop_cleanly(inst_path.clone());
    for conn in ln.incoming() {
        let Ok(c) = conn else { continue };
        let s = s.clone();
        std::thread::spawn(move || {
            if let Some(req) = http::read_request(&c) {
                let mut res = s.handle(&req);
                if req.method == "HEAD" {
                    res.body.clear();
                }
                http::write_response(&c, res);
            }
        });
    }
    let _ = std::fs::remove_file(inst_path);
    Ok(())
}

/// Ctrl+C or a log-out: remove the instance file before stopping.
fn stop_cleanly(inst: PathBuf) {
    INSTANCE.lock().unwrap_or_else(|e| e.into_inner()).replace(inst);
    #[cfg(unix)]
    unsafe {
        extern "C" fn on_signal(_: libc::c_int) {
            if let Ok(g) = INSTANCE.try_lock() {
                if let Some(p) = g.as_ref() {
                    let _ = std::fs::remove_file(p);
                }
            }
            unsafe { libc::_exit(0) };
        }
        libc::signal(libc::SIGINT, on_signal as *const () as libc::sighandler_t);
        libc::signal(libc::SIGTERM, on_signal as *const () as libc::sighandler_t);
    }
}

static INSTANCE: Mutex<Option<PathBuf>> = Mutex::new(None);
