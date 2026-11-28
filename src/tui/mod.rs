//! The interactive terminal interface (drive-atlas ui): a drive sidebar
//! (online and offline drives), a file panel that browses the catalog –
//! one or two side by side – and a preview with details, pictures and copies.

mod render;

use std::collections::HashMap;
use std::io::IsTerminal;
use std::path::PathBuf;
use std::sync::mpsc;
use std::time::{Duration, Instant};

use anyhow::{bail, Result};
use crossterm::event::{self, Event, KeyCode, KeyEvent, KeyEventKind, KeyModifiers};
use image::RgbaImage;

use crate::catalog::{has_thumb, Drive, Entry, Store};
use crate::drives::{self, Volume};
use crate::gotime::GoTime;
use crate::ops::{self, Plan, Step};
use crate::query::{self, Hit};
use crate::{diff, diskcheck, format, media, opener, scan};

#[derive(Clone)]
#[allow(clippy::large_enum_variant)] // a handful of items
enum SideItem {
    Header(&'static str),
    Drive(Drive),
    Volume(Volume),
}

#[derive(Default, Clone, Copy)]
struct Agg {
    files: i64,
    bytes: i64,
}

#[derive(Clone)]
struct DriveView {
    drive: Drive,
    children: HashMap<String, Vec<Entry>>,
    agg: HashMap<String, Agg>,
    cwd: String,
    cursor: usize,
    offset: usize,
    memory: HashMap<String, usize>,
}

impl DriveView {
    fn rows(&self) -> &[Entry] {
        self.children.get(&self.cwd).map(|v| v.as_slice()).unwrap_or(&[])
    }
    fn clamp(&mut self) {
        let n = self.rows().len();
        if self.cursor >= n {
            self.cursor = n.saturating_sub(1);
        }
    }
    fn selected(&self) -> Option<Entry> {
        self.rows().get(self.cursor).cloned()
    }
    fn enter(&mut self, dir: &str) {
        self.memory.insert(self.cwd.clone(), self.cursor);
        self.cwd = dir.into();
        self.cursor = self.memory.get(dir).copied().unwrap_or(0);
        self.offset = 0;
        self.clamp();
    }
    fn up(&mut self) -> bool {
        if self.cwd.is_empty() {
            return false;
        }
        let from = self.cwd.clone();
        self.memory.insert(self.cwd.clone(), self.cursor);
        self.cwd = dir_of(&self.cwd);
        self.cursor = self.rows().iter().position(|e| e.path == from).unwrap_or(0);
        self.offset = 0;
        true
    }
}

enum Msg {
    Progress(u64, u64),
    Done(String, Result<scan::ScanResult>),
    Health(String),
}

#[derive(PartialEq, Clone, Copy)]
enum Mode {
    Browse,
    Input,
    Results,
    Help,
    Diff,
}

/// Which panel has the keys.
#[derive(PartialEq, Clone, Copy)]
enum Focus {
    Side,
    Left,
    Right,
}

type InputDone = Box<dyn FnOnce(&mut App, String)>;

pub struct App<'a> {
    store: &'a Store,
    w: u16,
    h: u16,
    drives: Vec<Drive>,
    online: HashMap<String, Volume>,
    unknown: Vec<Volume>,
    items: Vec<SideItem>,
    side: Option<usize>,
    focus: Focus,
    views: HashMap<String, DriveView>,
    /// The left panel's drive (its view lives in `views`).
    cur: Option<String>,
    mode: Mode,
    input: String,
    input_prompt: String,
    input_done: Option<InputDone>,
    results: Vec<Hit>,
    res_total: usize,
    res_cur: usize,
    res_off: usize,
    res_query: String,
    status: String,
    status_at: Instant,
    preview: bool,
    dual: bool,
    right: Option<DriveView>,
    side_target: Focus,
    last_plan: String,
    diff_title: String,
    diff_lines: Vec<(char, String)>,
    diff_off: usize,
    thumbs: HashMap<PathBuf, RgbaImage>,
    copies: Option<HashMap<String, Vec<(String, String)>>>,
    scanning: String,
    tx: mpsc::Sender<Msg>,
    rx: mpsc::Receiver<Msg>,
    connected_at: HashMap<String, GoTime>,
    watcher: drives::Watcher,
    quit: bool,
}

/// Starts the interface; returns when the person quits.
pub fn run(store: &Store) -> Result<()> {
    if !std::io::stdout().is_terminal() || !std::io::stdin().is_terminal() {
        bail!("not a terminal; try `drive-atlas drives` or `drive-atlas search …`");
    }
    let mut term = ratatui::init();
    let (tx, rx) = mpsc::channel();
    let mut a = App {
        store,
        w: 0,
        h: 0,
        drives: Vec::new(),
        online: HashMap::new(),
        unknown: Vec::new(),
        items: Vec::new(),
        side: None,
        focus: Focus::Side,
        views: HashMap::new(),
        cur: None,
        mode: Mode::Browse,
        input: String::new(),
        input_prompt: String::new(),
        input_done: None,
        results: Vec::new(),
        res_total: 0,
        res_cur: 0,
        res_off: 0,
        res_query: String::new(),
        status: String::new(),
        status_at: Instant::now(),
        preview: true,
        dual: false,
        right: None,
        side_target: Focus::Left,
        last_plan: String::new(),
        diff_title: String::new(),
        diff_lines: Vec::new(),
        diff_off: 0,
        thumbs: HashMap::new(),
        copies: None,
        scanning: String::new(),
        tx,
        rx,
        connected_at: HashMap::new(),
        watcher: drives::Watcher::default(),
        quit: false,
    };
    a.refresh_drives(true);
    let _ = a.watcher.poll(); // remember the starting set of volumes
    a.set_status("Welcome! ↑↓ move · Enter open · Tab switch panel · / search · ? help · q quit");
    let mut last_poll = Instant::now();
    let res = (|| -> Result<()> {
        while !a.quit {
            term.draw(|f| render::draw(&mut a, f))?;
            if event::poll(Duration::from_millis(400))? {
                if let Event::Key(k) = event::read()? {
                    if k.kind != KeyEventKind::Release {
                        a.key(k);
                    }
                }
            }
            while let Ok(m) = a.rx.try_recv() {
                a.message(m);
            }
            if last_poll.elapsed() > Duration::from_secs(2) {
                last_poll = Instant::now();
                a.poll_drives();
            }
            a.status_expired();
        }
        Ok(())
    })();
    ratatui::restore();
    res
}

fn dir_of(p: &str) -> String {
    p.rsplit_once('/').map(|(d, _)| d.to_string()).unwrap_or_default()
}

impl App<'_> {
    fn set_status(&mut self, s: impl Into<String>) {
        self.status = s.into();
        self.status_at = Instant::now();
    }

    fn status_expired(&mut self) {
        if !self.status.is_empty() && self.status_at.elapsed() > Duration::from_secs(8) && self.scanning.is_empty() {
            self.status.clear();
        }
    }

    fn refresh_drives(&mut self, touch: bool) {
        let (online, matches) = match drives::connected(self.store) {
            Ok(x) => x,
            Err(e) => {
                self.set_status(format!("Could not list drives: {e}"));
                Default::default()
            }
        };
        if touch {
            drives::touch_connected(self.store, &matches);
        }
        self.online = online;
        self.unknown.clear();
        if let Ok(home) = drives::home_dir() {
            if !drives::home_catalogued(self.store) {
                // The computer's own disk is offered only as the home folder.
                let mut v = drives::folder_volume(&home.to_string_lossy());
                v.mount_point = "~".into();
                v.label = "This computer – home folder".into();
                v.device = home.to_string_lossy().into_owned();
                self.unknown.push(v);
            }
        }
        for m in &matches {
            if m.drive.is_none() && !drives::own_disk(&m.volume) {
                self.unknown.push(m.volume.clone());
            }
        }
        self.drives = self.store.drives();
        let online = &self.online;
        self.drives.sort_by_key(|d| !online.contains_key(&d.id));
        let sel = self.side.and_then(|i| self.items.get(i)).map(|it| match it {
            SideItem::Drive(d) => d.id.clone(),
            SideItem::Volume(v) => format!("vol:{}", v.mount_point),
            SideItem::Header(_) => String::new(),
        });
        self.items.clear();
        if !self.drives.is_empty() {
            self.items.push(SideItem::Header("DRIVES"));
        }
        self.items.extend(self.drives.iter().cloned().map(SideItem::Drive));
        if !self.unknown.is_empty() {
            self.items.push(SideItem::Header("CONNECTED, NOT ADDED"));
            self.items.extend(self.unknown.iter().cloned().map(SideItem::Volume));
        }
        self.side = self.items.iter().position(|it| match it {
            SideItem::Drive(d) => sel.as_deref() == Some(d.id.as_str()),
            SideItem::Volume(v) => sel.as_deref() == Some(format!("vol:{}", v.mount_point).as_str()),
            _ => false,
        });
        if self.side.is_none() {
            self.side = self.next_selectable(0, true);
        }
        for v in self.views.values_mut().chain(self.right.iter_mut()) {
            if let Some(d) = self.store.drive(&v.drive.id) {
                v.drive = d;
            }
        }
    }

    fn next_selectable(&self, from: usize, down: bool) -> Option<usize> {
        let mut i = from as isize;
        while i >= 0 && (i as usize) < self.items.len() {
            if !matches!(self.items[i as usize], SideItem::Header(_)) {
                return Some(i as usize);
            }
            i += if down { 1 } else { -1 };
        }
        None
    }

    fn poll_drives(&mut self) {
        let Ok((evs, _)) = self.watcher.poll() else { return };
        if evs.is_empty() {
            return;
        }
        self.refresh_drives(true);
        let mut msgs = Vec::new();
        for e in evs {
            let mp = e.volume.mount_point.clone();
            let here: Vec<(Drive, Volume)> = self
                .drives
                .iter()
                .filter_map(|d| self.online.get(&d.id).filter(|v| v.mount_point == mp).map(|v| (d.clone(), v.clone())))
                .collect();
            let name = here.first().map(|(d, _)| d.label.clone()).unwrap_or_else(|| e.volume.display());
            if e.connected {
                msgs.push(format!("🔌 connected: {name}"));
                for (d, v) in &here {
                    self.connected_at.insert(d.id.clone(), GoTime::now());
                    let (store_home, d2, v2, tx) = (self.store.home.clone(), d.clone(), v.clone(), self.tx.clone());
                    std::thread::spawn(move || {
                        if let Ok(st) = Store::open(store_home) {
                            if let Some(r) = diskcheck::on_connect(&st, &d2, &v2) {
                                let _ = tx.send(Msg::Health(format!(
                                    "{} {} health: {}  (drive-atlas health history {})",
                                    diskcheck::icon(&r.level),
                                    d2.label,
                                    r.summary,
                                    d2.label
                                )));
                            }
                        }
                    });
                }
                // Bring the catalog of a known drive up to date in the background.
                for (d, _) in &here {
                    if !d.no_auto_sync && d.role != "system" && d.folder.is_empty() && !d.last_scan.is_zero() && self.scanning.is_empty() {
                        self.start_scan(d.clone());
                    }
                }
            } else {
                msgs.push(format!("⏏ disconnected: {name} (still browsable offline)"));
                let gone: Vec<String> = self.connected_at.keys().filter(|id| !self.online.contains_key(*id)).cloned().collect();
                for id in gone {
                    let since = self.connected_at.remove(&id);
                    diskcheck::on_disconnect(self.store, &id, since);
                }
            }
        }
        self.copies = None;
        self.set_status(msgs.join(" · "));
    }

    fn load_view(&self, d: Drive) -> DriveView {
        let es = self.store.entries(&d.id).unwrap_or_default();
        let mut v = DriveView {
            drive: d,
            children: HashMap::new(),
            agg: HashMap::new(),
            cwd: String::new(),
            cursor: 0,
            offset: 0,
            memory: HashMap::new(),
        };
        let mut seen: std::collections::HashSet<String> = es.iter().filter(|e| e.is_dir).map(|e| e.path.clone()).collect();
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
        v
    }

    /// Reloads a view's catalog, keeping its folder and cursor.
    fn reload(&self, old: &DriveView) -> DriveView {
        let mut v = self.load_view(self.store.drive(&old.drive.id).unwrap_or_else(|| old.drive.clone()));
        v.cwd = if v.children.contains_key(&old.cwd) { old.cwd.clone() } else { String::new() };
        v.cursor = old.cursor;
        v.memory = old.memory.clone();
        v.clamp();
        v
    }

    fn open_view(&mut self, d: &Drive) {
        if !self.views.contains_key(&d.id) {
            let v = self.load_view(d.clone());
            self.views.insert(d.id.clone(), v);
        }
        if let Some(v) = self.views.get_mut(&d.id) {
            v.drive = d.clone();
        }
        self.cur = Some(d.id.clone());
    }

    fn left(&self) -> Option<&DriveView> {
        self.cur.as_ref().and_then(|id| self.views.get(id))
    }

    fn panel_mut(&mut self, f: Focus) -> Option<&mut DriveView> {
        match f {
            Focus::Right => self.right.as_mut(),
            _ => {
                let id = self.cur.clone()?;
                self.views.get_mut(&id)
            }
        }
    }

    fn panel(&self, f: Focus) -> Option<&DriveView> {
        match f {
            Focus::Right => self.right.as_ref(),
            _ => self.left(),
        }
    }

    fn abs_path(&self, d: &Drive, rel: &str) -> Option<PathBuf> {
        let vol = self.online.get(&d.id)?;
        let root = PathBuf::from(&vol.mount_point).join(&d.scan_root);
        Some(if rel.is_empty() { root } else { root.join(rel) })
    }

    fn offline_msg(d: &Drive) -> String {
        let mut s = format!("⚠ {} is offline – connect it to open files", d.label);
        if !d.location.is_empty() {
            s += &format!(" (location: {})", d.location);
        }
        s
    }

    fn page_size(&self) -> usize {
        (self.h as usize).saturating_sub(4).max(1)
    }

    // ---------- keys ----------

    fn key(&mut self, k: KeyEvent) {
        if k.code == KeyCode::Char('c') && k.modifiers.contains(KeyModifiers::CONTROL) {
            self.quit = true;
            return;
        }
        match self.mode {
            Mode::Input => return self.key_input(k),
            Mode::Help => {
                self.mode = Mode::Browse;
                return;
            }
            Mode::Diff => return self.key_diff(k),
            Mode::Results => return self.key_results(k),
            Mode::Browse => {}
        }
        match k.code {
            KeyCode::Char('q') => self.quit = true,
            KeyCode::Char('?') => self.mode = Mode::Help,
            KeyCode::Char('/') => self.start_input("Search: ", &self.res_query.clone(), Box::new(|a, s| a.run_search(&s))),
            KeyCode::Tab => self.next_focus(false),
            KeyCode::BackTab => self.next_focus(true),
            KeyCode::Char('|') => self.toggle_dual(),
            KeyCode::Char('p') => self.preview = !self.preview,
            KeyCode::Char('R') => {
                self.refresh_drives(true);
                self.set_status("Drive list refreshed");
            }
            _ => match self.focus {
                Focus::Side => self.key_side(k),
                f => self.key_panel(f, k),
            },
        }
    }

    fn side_sel(&self) -> Option<SideItem> {
        self.side.and_then(|i| self.items.get(i)).cloned()
    }

    fn key_side(&mut self, k: KeyEvent) {
        let side = self.side.unwrap_or(0);
        match k.code {
            KeyCode::Up | KeyCode::Char('k') => {
                if let Some(n) = side.checked_sub(1).and_then(|s| self.next_selectable(s, false)) {
                    self.side = Some(n);
                }
            }
            KeyCode::Down | KeyCode::Char('j') => {
                if let Some(n) = self.next_selectable(side + 1, true) {
                    self.side = Some(n);
                }
            }
            KeyCode::Home | KeyCode::Char('g') => self.side = self.next_selectable(0, true),
            KeyCode::End | KeyCode::Char('G') => self.side = self.next_selectable(self.items.len().saturating_sub(1), false),
            KeyCode::Enter | KeyCode::Right | KeyCode::Char('l') => match self.side_sel() {
                Some(SideItem::Drive(d)) if self.dual && self.side_target == Focus::Right => {
                    self.right = Some(self.load_view(d));
                    self.focus = Focus::Right;
                }
                Some(SideItem::Drive(d)) => {
                    self.open_view(&d);
                    self.focus = Focus::Left;
                    if d.last_scan.is_zero() {
                        self.set_status("This drive has not been scanned yet – press r to scan it");
                    }
                }
                Some(SideItem::Volume(v)) => self.add_volume(v),
                _ => {}
            },
            KeyCode::Char('r') => {
                if let Some(SideItem::Drive(d)) = self.side_sel() {
                    self.start_scan(d);
                }
            }
            KeyCode::Char('L') => {
                if let Some(SideItem::Drive(d)) = self.side_sel() {
                    self.prompt_label(d);
                }
            }
            KeyCode::Char('W') => {
                if let Some(SideItem::Drive(d)) = self.side_sel() {
                    self.prompt_location(d);
                }
            }
            KeyCode::Char('o') => {
                if let Some(SideItem::Drive(d)) = self.side_sel() {
                    match self.abs_path(&d, "") {
                        Some(p) => {
                            let _ = opener::open(&p);
                        }
                        None => self.set_status(Self::offline_msg(&d)),
                    }
                }
            }
            _ => {}
        }
    }

    fn key_panel(&mut self, f: Focus, k: KeyEvent) {
        if self.panel(f).is_none() {
            self.side_target = f;
            self.focus = Focus::Side;
            return;
        }
        if self.dual && self.dual_key(f, k) {
            return;
        }
        let page = self.page_size();
        let mut open: Option<(Drive, String)> = None;
        let mut reveal: Option<(Drive, String)> = None;
        let mut to_side = false;
        let mut scan: Option<Drive> = None;
        let mut label: Option<Drive> = None;
        {
            let v = self.panel_mut(f).unwrap();
            let n = v.rows().len();
            match k.code {
                KeyCode::Up | KeyCode::Char('k') => v.cursor = v.cursor.saturating_sub(1),
                KeyCode::Down | KeyCode::Char('j') => v.cursor += 1,
                KeyCode::PageUp => v.cursor = v.cursor.saturating_sub(page),
                KeyCode::PageDown => v.cursor += page,
                KeyCode::Home | KeyCode::Char('g') => v.cursor = 0,
                KeyCode::End | KeyCode::Char('G') => v.cursor = n.saturating_sub(1),
                KeyCode::Enter | KeyCode::Right | KeyCode::Char('l') => {
                    if let Some(e) = v.selected() {
                        if e.is_dir {
                            v.enter(&e.path);
                        } else {
                            open = Some((v.drive.clone(), e.path));
                        }
                    }
                }
                KeyCode::Left | KeyCode::Char('h') | KeyCode::Backspace => {
                    if !v.up() {
                        to_side = true;
                    }
                }
                KeyCode::Char('o') => open = v.selected().map(|e| (v.drive.clone(), e.path)),
                KeyCode::Char('O') => reveal = v.selected().map(|e| (v.drive.clone(), e.path)),
                KeyCode::Char('r') => scan = Some(v.drive.clone()),
                KeyCode::Char('L') => label = Some(v.drive.clone()),
                _ => {}
            }
            v.clamp();
        }
        if to_side {
            self.side_target = f;
            self.focus = Focus::Side;
        }
        if let Some((d, p)) = open {
            self.open(&d, &p);
        }
        if let Some((d, p)) = reveal {
            match self.abs_path(&d, &p) {
                Some(p) => {
                    let _ = opener::reveal(&p, p.parent().unwrap_or(&p));
                }
                None => self.set_status(Self::offline_msg(&d)),
            }
        }
        if let Some(d) = scan {
            self.start_scan(d);
        }
        if let Some(d) = label {
            self.prompt_label(d);
        }
    }

    fn open(&mut self, d: &Drive, rel: &str) {
        let Some(p) = self.abs_path(d, rel) else { return self.set_status(Self::offline_msg(d)) };
        if !p.exists() {
            return self.set_status("File not found on the drive any more – press r to rescan");
        }
        match opener::open(&p) {
            Ok(()) => self.set_status(format!("Opened {}", rel.rsplit('/').next().unwrap_or(rel))),
            Err(e) => self.set_status(format!("Could not open: {e}")),
        }
    }

    fn start_input(&mut self, prompt: &str, initial: &str, done: InputDone) {
        self.mode = Mode::Input;
        self.input_prompt = prompt.into();
        self.input = initial.into();
        self.input_done = Some(done);
    }

    fn key_input(&mut self, k: KeyEvent) {
        let ctrl = k.modifiers.contains(KeyModifiers::CONTROL);
        match k.code {
            KeyCode::Esc => self.mode = Mode::Browse,
            KeyCode::Enter => {
                self.mode = Mode::Browse;
                if let Some(f) = self.input_done.take() {
                    let s = self.input.clone();
                    f(self, s);
                }
            }
            KeyCode::Backspace => {
                self.input.pop();
            }
            KeyCode::Char('u') if ctrl => self.input.clear(),
            KeyCode::Char('w') if ctrl => {
                let s = self.input.trim_end_matches(' ');
                self.input = match s.rfind(' ') {
                    Some(i) => s[..=i].to_string(),
                    None => String::new(),
                };
            }
            KeyCode::Char(c) if !ctrl => self.input.push(c),
            _ => {}
        }
    }

    fn run_search(&mut self, s: &str) {
        let s = s.trim().to_string();
        self.res_query = s.clone();
        if s.is_empty() {
            return;
        }
        let q = match query::parse(&s) {
            Ok(q) => q,
            Err(e) => return self.set_status(format!("Search: {e}")),
        };
        let on: HashMap<String, bool> = self.online.keys().map(|k| (k.clone(), true)).collect();
        match query::run(self.store, &q, &on, 5000) {
            Err(e) => self.set_status(format!("Search failed: {e}")),
            Ok((hits, total)) => {
                (self.results, self.res_total, self.res_cur, self.res_off) = (hits, total, 0, 0);
                self.mode = Mode::Results;
                if total == 0 {
                    self.set_status(format!("Nothing found for “{s}”"));
                } else {
                    self.set_status(format!("{} results · Enter go to file · o open · Esc back", format::int(total as i64)));
                }
            }
        }
    }

    fn key_results(&mut self, k: KeyEvent) {
        let page = self.page_size();
        match k.code {
            KeyCode::Esc | KeyCode::Char('q') | KeyCode::Left | KeyCode::Char('h') => {
                self.mode = Mode::Browse;
                return;
            }
            KeyCode::Char('/') => return self.start_input("Search: ", &self.res_query.clone(), Box::new(|a, s| a.run_search(&s))),
            KeyCode::Up | KeyCode::Char('k') => self.res_cur = self.res_cur.saturating_sub(1),
            KeyCode::Down | KeyCode::Char('j') => self.res_cur += 1,
            KeyCode::PageUp => self.res_cur = self.res_cur.saturating_sub(page),
            KeyCode::PageDown => self.res_cur += page,
            KeyCode::Home | KeyCode::Char('g') => self.res_cur = 0,
            KeyCode::End | KeyCode::Char('G') => self.res_cur = self.results.len().saturating_sub(1),
            KeyCode::Char('o') => {
                if let Some(h) = self.hit() {
                    self.open(&h.drive, &h.entry.path);
                }
            }
            KeyCode::Enter | KeyCode::Right | KeyCode::Char('l') => {
                if let Some(h) = self.hit() {
                    self.jump_to(&h.drive, &h.entry);
                }
            }
            _ => {}
        }
        self.res_cur = self.res_cur.min(self.results.len().saturating_sub(1));
    }

    fn hit(&self) -> Option<Hit> {
        self.results.get(self.res_cur).cloned()
    }

    fn jump_to(&mut self, d: &Drive, e: &Entry) {
        self.open_view(d);
        if let Some(v) = self.panel_mut(Focus::Left) {
            v.enter(e.dir());
            if let Some(i) = v.rows().iter().position(|r| r.path == e.path) {
                v.cursor = i;
            }
        }
        self.focus = Focus::Left;
        self.mode = Mode::Browse;
        if let Some(i) = self.items.iter().position(|it| matches!(it, SideItem::Drive(x) if x.id == d.id)) {
            self.side = Some(i);
        }
    }

    fn update_label(&mut self, d: &Drive, s: &str) {
        let _ = self.store.update_drive(&d.id, |dd| dd.label = s.into());
        if let Some(vol) = self.online.get(&d.id) {
            if d.has_marker {
                let root = std::path::Path::new(&vol.mount_point);
                if let Ok(mut m) = drives::read_marker(root) {
                    if m.id == d.id {
                        m.label = s.into();
                        let _ = drives::write_marker(root, m);
                    }
                }
            }
        }
    }

    fn prompt_label(&mut self, d: Drive) {
        let prompt = format!("New label for {}: ", d.label);
        let initial = d.label.clone();
        self.start_input(
            &prompt,
            &initial,
            Box::new(move |a, s| {
                let s = s.trim().to_string();
                if s.is_empty() || s == d.label {
                    return;
                }
                a.update_label(&d, &s);
                a.refresh_drives(false);
                a.set_status(format!("Renamed to {s}"));
            }),
        );
    }

    fn prompt_location(&mut self, d: Drive) {
        let prompt = format!("Where is {} kept? ", d.label);
        let initial = d.location.clone();
        self.start_input(
            &prompt,
            &initial,
            Box::new(move |a, s| {
                let _ = a.store.update_drive(&d.id, |dd| dd.location = s.trim().into());
                a.refresh_drives(false);
                a.set_status("Location saved");
            }),
        );
    }

    fn add_volume(&mut self, v: Volume) {
        if v.mount_point == "~" {
            return self.start_input(
                "Label for your home folder: ",
                "This computer",
                Box::new(|a, s| {
                    let label = s.trim();
                    let label = if label == "This computer" { "" } else { label };
                    match drives::add_folder(a.store, "~", label) {
                        Err(e) => a.set_status(format!("Could not add your home folder: {e}")),
                        Ok(d) => {
                            a.refresh_drives(true);
                            let d = a.store.drive(&d.id).unwrap_or(d);
                            a.start_scan(d);
                        }
                    }
                }),
            );
        }
        let prompt = format!("Label for {}: ", v.display());
        let initial = v.display();
        self.start_input(
            &prompt,
            &initial,
            Box::new(move |a, s| match drives::register(a.store, &v, s.trim(), false) {
                Err(e) => a.set_status(format!("Could not add drive: {e}")),
                Ok((d, warn)) => {
                    a.refresh_drives(true);
                    if let Some(w) = warn.filter(|w| !w.is_empty()) {
                        a.set_status(format!("⚠ {w}"));
                    }
                    a.start_scan(d);
                }
            }),
        );
    }

    // ---------- scanning ----------

    fn start_scan(&mut self, d: Drive) {
        if !self.scanning.is_empty() {
            return self.set_status(format!("A scan is already running: {}", self.scanning));
        }
        let Some(vol) = self.online.get(&d.id).cloned() else { return self.set_status(Self::offline_msg(&d)) };
        let mount = if d.folder.is_empty() { vol.mount_point.clone() } else { d.folder.clone() };
        self.scanning = d.label.clone();
        self.set_status(format!("Scanning {}…", d.label));
        let (home, tx) = (self.store.home.clone(), self.tx.clone());
        std::thread::spawn(move || {
            let res = (|| {
                let st = Store::open(home)?;
                let tx2 = tx.clone();
                let mut last = Instant::now();
                let mut progress = move |files: u64, bytes: u64, _p: &str| {
                    if last.elapsed() > Duration::from_millis(200) {
                        last = Instant::now();
                        let _ = tx2.send(Msg::Progress(files, bytes));
                    }
                };
                let sub = if d.folder.is_empty() { d.scan_root.clone() } else { String::new() };
                scan::scan_drive(
                    &st,
                    &d,
                    std::path::Path::new(&mount),
                    &sub,
                    scan::Options { progress: Some(&mut progress), ..Default::default() },
                )
            })();
            let _ = tx.send(Msg::Done(d.id.clone(), res));
        });
    }

    fn message(&mut self, m: Msg) {
        match m {
            Msg::Health(s) => self.set_status(s),
            Msg::Progress(files, bytes) => {
                self.set_status(format!("Scanning {} – {} files, {}", self.scanning, format::int(files as i64), format::usize_fmt(bytes)))
            }
            Msg::Done(id, res) => {
                let name = std::mem::take(&mut self.scanning);
                let r = match res {
                    Err(e) => return self.set_status(format!("Scan of {name} failed: {e}")),
                    Ok(r) => r,
                };
                let mut msg = format!(
                    "✔ {name} scanned: {} files, {} folders, {} in {}",
                    format::int(r.files as i64),
                    format::int(r.dirs as i64),
                    format::usize_fmt(r.bytes),
                    crate::web::go_duration(r.duration)
                );
                if r.errors > 0 {
                    msg += &format!(" ({} unreadable)", r.errors);
                }
                self.set_status(msg);
                // The catalog was written by the scan's own Store: read it again.
                let _ = self.store.reload();
                self.refresh_drives(false);
                if let Some(old) = self.views.get(&id).cloned() {
                    let v = self.reload(&old);
                    self.views.insert(id.clone(), v);
                }
                if let Some(old) = self.right.clone().filter(|v| v.drive.id == id) {
                    self.right = Some(self.reload(&old));
                }
                self.copies = None;
                self.thumbs.clear();
            }
        }
    }

    // ---------- copies and pictures ----------

    fn copies_of(&mut self, drive_id: &str, e: &Entry) -> Vec<(String, String)> {
        let key = if e.hash.is_empty() { &e.quick_hash } else { &e.hash };
        if key.is_empty() || e.is_dir {
            return Vec::new();
        }
        let store = self.store;
        let idx = self.copies.get_or_insert_with(|| {
            let mut m: HashMap<String, Vec<(String, String)>> = HashMap::new();
            for d in store.drives() {
                for x in store.entries(&d.id).unwrap_or_default().iter().filter(|x| !x.is_dir) {
                    if !x.hash.is_empty() {
                        m.entry(x.hash.clone()).or_default().push((d.id.clone(), x.path.clone()));
                    }
                    if !x.quick_hash.is_empty() {
                        m.entry(x.quick_hash.clone()).or_default().push((d.id.clone(), x.path.clone()));
                    }
                }
            }
            m
        });
        idx.get(key).into_iter().flatten().filter(|(d, p)| !(d == drive_id && p == &e.path)).cloned().collect()
    }

    fn thumb_for(&mut self, d: &Drive, e: &Entry) -> Option<(RgbaImage, String)> {
        let (mut p, mut note) = (None, String::new());
        if e.is_dir {
            p = Some(self.store.folder_cover_path(&d.id, &e.path));
            note = "folder cover".into();
        } else if e.thumb {
            p = Some(self.store.thumb_path(&d.id, &e.path));
        } else {
            let tp = self.store.thumb_path(&d.id, &e.path);
            if has_thumb(&tp) {
                p = Some(tp);
            } else if media::decodable(&e.ext()) {
                // Make one now if the drive is connected.
                if let Some(src) = self.abs_path(d, &e.path) {
                    if let Ok(t) = media::thumbnail(&src, &e.ext(), 256) {
                        if let Some(dir) = tp.parent() {
                            let _ = std::fs::create_dir_all(dir);
                        }
                        if std::fs::write(&tp, &t.jpeg).is_ok() {
                            p = Some(tp);
                        }
                    }
                }
            }
            if p.is_none() {
                let cp = self.store.folder_cover_path(&d.id, e.dir());
                if has_thumb(&cp) && media::is_photo(&e.ext()) {
                    p = Some(cp);
                    note = "folder cover (no preview saved for this file)".into();
                }
            }
        }
        let p = p.filter(|p| has_thumb(p))?;
        if let Some(im) = self.thumbs.get(&p) {
            return Some((im.clone(), note));
        }
        let im = image::open(&p).ok()?.to_rgba8();
        self.thumbs.insert(p, im.clone());
        Some((im, note))
    }

    // ---------- two panels ----------

    fn toggle_dual(&mut self) {
        self.dual = !self.dual;
        if !self.dual {
            if self.focus == Focus::Right {
                self.focus = Focus::Left;
            }
            return self.set_status("One panel");
        }
        if self.right.is_none() {
            if let Some(l) = self.left() {
                let mut r = l.clone();
                (r.cursor, r.offset, r.memory) = (0, 0, HashMap::new());
                self.right = Some(r);
            }
        }
        if self.right.is_none() {
            self.side_target = Focus::Right;
            self.focus = Focus::Side;
            return self.set_status("Two panels: pick a drive for the right panel and press Enter");
        }
        self.focus = Focus::Right;
        self.set_status("Two panels: c copy · m move · = compare · u undo · Tab switch");
    }

    fn next_focus(&mut self, back: bool) {
        if !self.dual {
            self.focus = if self.focus == Focus::Side && self.cur.is_some() { Focus::Left } else { Focus::Side };
            return;
        }
        let order = [Focus::Side, Focus::Left, Focus::Right];
        let mut i = order.iter().position(|f| *f == self.focus).unwrap_or(0);
        for _ in 0..3 {
            i = if back { (i + 2) % 3 } else { (i + 1) % 3 };
            let f = order[i];
            if (f == Focus::Left && self.cur.is_none()) || (f == Focus::Right && self.right.is_none()) {
                continue;
            }
            self.focus = f;
            if f == Focus::Side {
                self.side_target = Focus::Left;
            }
            return;
        }
    }

    fn roots(&self) -> ops::Roots {
        self.online
            .iter()
            .filter_map(|(id, vol)| self.store.drive(id).map(|d| (id.clone(), PathBuf::from(&vol.mount_point).join(&d.scan_root))))
            .collect()
    }

    fn dual_key(&mut self, f: Focus, k: KeyEvent) -> bool {
        let other = if f == Focus::Right { Focus::Left } else { Focus::Right };
        match k.code {
            KeyCode::Char(c @ ('c' | 'm')) => {
                let (Some(v), Some(dst)) = (self.panel(f).cloned(), self.panel(other).cloned()) else {
                    self.set_status("Select a file, and open a folder in the other panel");
                    return true;
                };
                let Some(e) = v.selected() else {
                    self.set_status("Select a file, and open a folder in the other panel");
                    return true;
                };
                if e.is_dir {
                    self.set_status("Copy and move work on files; for folders make a plan (drive-atlas folders / flatten)");
                    return true;
                }
                let op = if c == 'm' { ops::MOVE } else { ops::COPY };
                if op == ops::MOVE && dst.drive.id != v.drive.id {
                    self.set_status("Moves stay on one drive – press c to copy to the other drive (then remove the original yourself)");
                    return true;
                }
                let to = if dst.cwd.is_empty() { e.name().to_string() } else { format!("{}/{}", dst.cwd, e.name()) };
                if to == e.path {
                    self.set_status("That is the same folder");
                    return true;
                }
                let title = format!("{} {}", if op == ops::MOVE { "Move" } else { "Copy" }, e.name());
                let mut st = Step::new(op, &v.drive.id, &e.path, &to, "");
                if op == ops::COPY {
                    st.to_drive = dst.drive.id.clone();
                }
                let mut p = Plan { kind: "panel".into(), title, steps: vec![st], ..Default::default() };
                if let Err(err) = ops::save(self.store, &mut p) {
                    self.set_status(format!("⚠ {err}"));
                    return true;
                }
                match ops::apply(self.store, &mut p, &self.roots(), false) {
                    Err(err) => self.set_status(format!("⚠ {err}")),
                    Ok(r) if r.waiting > 0 => {
                        self.set_status("⚠ both drives must be connected");
                        let _ = ops::remove(self.store, &p.id);
                    }
                    Ok(r) if r.failed > 0 => {
                        self.set_status(format!("⚠ {}", p.steps[0].error));
                        let _ = ops::remove(self.store, &p.id);
                    }
                    Ok(_) => {
                        self.last_plan = p.id.clone();
                        let verb = if op == ops::MOVE { "Moved" } else { "Copied (checked)" };
                        self.set_status(format!("{verb} {} → {}:/{} · u undo", e.name(), dst.drive.label, dst.cwd));
                    }
                }
                self.reload_panels();
                true
            }
            KeyCode::Char('u') => {
                if self.last_plan.is_empty() {
                    self.set_status("Nothing to undo here (older changes: drive-atlas plans / drive-atlas undo)");
                    return true;
                }
                let res = ops::load(self.store, &self.last_plan).and_then(|mut p| ops::undo(self.store, &mut p, &self.roots()).map(|_| p));
                match res {
                    Err(e) => self.set_status(format!("⚠ {e}")),
                    Ok(p) => {
                        self.set_status(format!("Undone: {}", p.title));
                        self.last_plan.clear();
                    }
                }
                self.reload_panels();
                true
            }
            KeyCode::Char('=') => {
                self.compare();
                true
            }
            _ => false,
        }
    }

    fn reload_panels(&mut self) {
        let _ = self.store.reload();
        let ids: Vec<String> = self.cur.iter().chain(self.right.as_ref().map(|r| &r.drive.id)).cloned().collect();
        for id in ids {
            if let Some(old) = self.views.get(&id).cloned() {
                let v = self.reload(&old);
                self.views.insert(id.clone(), v);
            }
        }
        if let Some(old) = self.right.clone() {
            self.right = Some(self.reload(&old));
        }
        self.refresh_drives(false);
    }

    fn compare(&mut self) {
        let (Some(l), Some(r)) = (self.left().cloned(), self.right.clone()) else { return };
        let (Some(ea), Some(eb)) = (l.selected(), r.selected()) else {
            return self.set_status("Select a file in each panel to compare them");
        };
        if ea.is_dir || eb.is_dir {
            return self.set_status("Select a file in each panel to compare them");
        }
        let (Some(pa), Some(pb)) = (self.abs_path(&l.drive, &ea.path), self.abs_path(&r.drive, &eb.path)) else {
            return self.set_status("Both drives must be connected to compare files");
        };
        let res = match diff::files(&pa, &pb) {
            Ok(r) => r,
            Err(e) => return self.set_status(format!("⚠ {e}")),
        };
        self.diff_title = format!("{}  ({} → {})", res.summary, format::size(res.size_a), format::size(res.size_b));
        self.diff_lines = match res.kind.as_str() {
            "text" => res.lines.iter().map(|l| (l.op as char, format!("{} {}", l.op as char, l.text))).collect(),
            "sheet" => res.cells.iter().map(|c| ('~', format!("  {}!{}  {:?} → {:?}", c.sheet, c.reference, c.old, c.new))).collect(),
            "image" => vec![(
                ' ',
                format!(
                    "  {:.0}% of the picture differs. See the changes marked in red in the window app (Clean up → compare) or with drive-atlas diff --image.",
                    res.changed * 100.0
                ),
            )],
            _ => Vec::new(),
        };
        self.diff_off = 0;
        self.mode = Mode::Diff;
    }

    fn key_diff(&mut self, k: KeyEvent) {
        let page = self.page_size();
        match k.code {
            KeyCode::Up | KeyCode::Char('k') => self.diff_off = self.diff_off.saturating_sub(1),
            KeyCode::Down | KeyCode::Char('j') => self.diff_off += 1,
            KeyCode::PageUp => self.diff_off = self.diff_off.saturating_sub(page),
            KeyCode::PageDown | KeyCode::Char(' ') => self.diff_off += page,
            _ => {
                self.mode = Mode::Browse;
                return;
            }
        }
        self.diff_off = self.diff_off.min(self.diff_lines.len().saturating_sub(1));
    }
}
