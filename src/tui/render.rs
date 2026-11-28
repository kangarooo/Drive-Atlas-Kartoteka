//! Drawing the terminal interface.

use ratatui::layout::Rect;
use ratatui::style::{Color, Modifier, Style};
use ratatui::text::{Line, Span};
use ratatui::widgets::Paragraph;
use ratatui::Frame;

use super::{App, DriveView, Focus, Mode, SideItem};
use crate::catalog::Entry;
use crate::drives::MARKER_NAME;
use crate::media::{self, Kind};
use crate::{format, organize};

fn s() -> Style {
    Style::default()
}
fn bold() -> Style {
    s().add_modifier(Modifier::BOLD)
}
fn dim() -> Style {
    s().add_modifier(Modifier::DIM)
}
fn rev() -> Style {
    s().add_modifier(Modifier::REVERSED)
}
fn sel_dim() -> Style {
    s().bg(Color::Indexed(238))
}
fn fg(c: Color) -> Style {
    s().fg(c)
}
const GREY: Color = Color::DarkGray;

/// Pads or shortens to exactly w cells.
fn fit(text: &str, w: usize) -> String {
    let n = text.chars().count();
    if n <= w {
        format!("{text}{}", " ".repeat(w - n))
    } else if w == 0 {
        String::new()
    } else {
        text.chars().take(w - 1).collect::<String>() + "…"
    }
}

/// Keeps the end: "…/long/path/file.jpg".
fn fit_left(text: &str, w: usize) -> String {
    let n = text.chars().count();
    if n <= w {
        return fit(text, w);
    }
    if w == 0 {
        return String::new();
    }
    "…".to_string() + &text.chars().skip(n - w + 1).collect::<String>()
}

fn pad_left(text: &str, w: usize) -> String {
    let n = text.chars().count();
    if n >= w {
        fit(text, w)
    } else {
        format!("{}{text}", " ".repeat(w - n))
    }
}

fn cell(text: &str, w: usize, st: Style) -> Line<'static> {
    Line::from(Span::styled(fit(text, w), st))
}

fn date(unix: i64) -> String {
    if unix == 0 {
        String::new()
    } else {
        organize::format_date(unix, "YYYY-MM-DD hh:mm")
    }
}

pub(super) fn draw(a: &mut App, f: &mut Frame) {
    let area = f.area();
    (a.w, a.h) = (area.width, area.height);
    let (w, h) = (area.width as usize, area.height as usize);
    if w < 40 || h < 8 {
        f.render_widget(Paragraph::new("Terminal too small"), area);
        return;
    }
    let body_h = h - 2;
    let sw = (w / 4).clamp(22, 34);
    let pw = if a.preview && w >= 90 && a.mode != Mode::Help && !a.dual { (w * 34 / 100).min(56) } else { 0 };
    let mut fw = w - sw - 1;
    if pw > 0 {
        fw -= pw + 1;
    }
    f.render_widget(Paragraph::new(title_bar(a, w)), Rect::new(0, 0, w as u16, 1));
    let side = render_side(a, sw, body_h);
    f.render_widget(Paragraph::new(side), Rect::new(0, 1, sw as u16, body_h as u16));
    let sep: Vec<Line> = (0..body_h).map(|_| Line::from(Span::styled("│", fg(GREY)))).collect();
    f.render_widget(Paragraph::new(sep.clone()), Rect::new(sw as u16, 1, 1, body_h as u16));
    let x = sw as u16 + 1;
    match a.mode {
        Mode::Results => f.render_widget(Paragraph::new(render_results(a, fw, body_h)), Rect::new(x, 1, fw as u16, body_h as u16)),
        Mode::Help => f.render_widget(Paragraph::new(render_help(fw, body_h)), Rect::new(x, 1, fw as u16, body_h as u16)),
        Mode::Diff => f.render_widget(Paragraph::new(render_diff(a, fw, body_h)), Rect::new(x, 1, fw as u16, body_h as u16)),
        _ if a.dual => {
            let lw = (fw - 1) / 2;
            let l = render_panel(a, Focus::Left, lw, body_h);
            let r = render_panel(a, Focus::Right, fw - 1 - lw, body_h);
            f.render_widget(Paragraph::new(l), Rect::new(x, 1, lw as u16, body_h as u16));
            f.render_widget(Paragraph::new(sep.clone()), Rect::new(x + lw as u16, 1, 1, body_h as u16));
            f.render_widget(Paragraph::new(r), Rect::new(x + lw as u16 + 1, 1, (fw - 1 - lw) as u16, body_h as u16));
        }
        _ => f.render_widget(Paragraph::new(render_panel(a, Focus::Left, fw, body_h)), Rect::new(x, 1, fw as u16, body_h as u16)),
    }
    if pw > 0 {
        let px = x + fw as u16;
        f.render_widget(Paragraph::new(sep), Rect::new(px, 1, 1, body_h as u16));
        let prev = render_preview(a, pw, body_h);
        f.render_widget(Paragraph::new(prev), Rect::new(px + 1, 1, pw as u16, body_h as u16));
    }
    f.render_widget(Paragraph::new(status_bar(a, w)), Rect::new(0, (h - 1) as u16, w as u16, 1));
}

fn title_bar(a: &App, w: usize) -> Line<'static> {
    let on = a.online.keys().filter(|id| a.drives.iter().any(|d| &d.id == *id)).count();
    let off = a.drives.len() - on;
    let right = format!("{on} online · {off} offline ");
    let left = " Drive Atlas";
    let st = bold().fg(Color::White).bg(Color::Blue);
    let gap = w as isize - left.chars().count() as isize - right.chars().count() as isize;
    if gap < 1 {
        return cell(left, w, st);
    }
    Line::from(Span::styled(format!("{left}{}{right}", " ".repeat(gap as usize)), st))
}

fn status_bar(a: &App, w: usize) -> Line<'static> {
    if a.mode == Mode::Input {
        return cell(&format!(" {}{}▏", a.input_prompt, a.input), w, bold());
    }
    let msg = if a.status.is_empty() { hints(a) } else { a.status.clone() };
    cell(&format!(" {msg}"), w, dim())
}

fn hints(a: &App) -> String {
    match a.mode {
        Mode::Results => return "Enter go to · o open · / new search · Esc back".into(),
        Mode::Diff => return "↑ ↓ scroll · Esc back".into(),
        _ => {}
    }
    if a.focus == Focus::Side {
        if a.dual {
            let which = if a.side_target == Focus::Right { "right" } else { "left" };
            return format!("Enter open the drive in the {which} panel · Tab panels · | one panel · q quit");
        }
        return "Enter browse/add · r rescan · L label · W location · / search · | two panels · ? help · q quit".into();
    }
    if a.dual {
        return "c copy → other panel · m move · = compare · u undo · Tab switch · | one panel · ? help".into();
    }
    "Enter open · ← back · o open · O show in folder · r rescan · / search · p preview · | two panels · ? help".into()
}

fn render_side(a: &App, w: usize, h: usize) -> Vec<Line<'static>> {
    if a.items.is_empty() {
        return vec![cell(" No drives yet", w, dim()), cell(" Plug one in or run", w, dim()), cell("   drive-atlas add <path>", w, dim())];
    }
    let side = a.side.unwrap_or(0);
    let start = if side >= h { side - h + 1 } else { 0 };
    let mut lines = Vec::new();
    for (i, it) in a.items.iter().enumerate().skip(start).take(h) {
        let sel = Some(i) == a.side;
        let sel_style = if a.focus == Focus::Side { rev() } else { sel_dim() };
        match it {
            SideItem::Header(t) => lines.push(cell(&format!(" {t}"), w, bold().fg(Color::Blue))),
            SideItem::Drive(d) => {
                let on = a.online.contains_key(&d.id);
                let (icon, ic) = if on { ("●", Color::Green) } else { ("○", GREY) };
                if sel {
                    lines.push(cell(&format!(" {icon} {}", d.label), w, sel_style));
                } else {
                    let lab = fit(&d.label, w.saturating_sub(3));
                    lines.push(Line::from(vec![
                        Span::raw(" "),
                        Span::styled(icon, fg(ic)),
                        Span::raw(" "),
                        Span::styled(lab, if on { s() } else { fg(GREY) }),
                    ]));
                }
            }
            SideItem::Volume(v) => {
                let st = if sel { sel_style.fg(Color::Yellow) } else { fg(Color::Yellow) };
                lines.push(cell(&format!(" + {}", v.display()), w, st));
            }
        }
    }
    lines
}

fn kind_icon(e: &Entry) -> &'static str {
    if e.is_dir {
        return "▸";
    }
    match media::kind_of(&e.ext()) {
        Kind::Image => "◩",
        Kind::Raw => "◪",
        Kind::Video => "▶",
        Kind::Audio => "♪",
        Kind::Doc => "≡",
        Kind::Archive => "▤",
        Kind::Other => "·",
    }
}

fn render_panel(a: &mut App, which: Focus, w: usize, h: usize) -> Vec<Line<'static>> {
    let active = a.focus == which;
    let online = a.online.clone();
    let Some(v) = a.panel_mut(which) else {
        return vec![
            cell("", w, s()),
            cell("  Pick a drive on the left and press Enter.", w, s()),
            cell("", w, s()),
            cell("  ● connected   ○ offline (still browsable)", w, dim()),
            cell("  + connected but not added yet", w, dim()),
        ];
    };
    let on = online.contains_key(&v.drive.id);
    let mut crumb = format!("{}:/{}", v.drive.label, v.cwd);
    let mut hdr = bold();
    if !on {
        crumb += "  (offline)";
        hdr = bold().fg(GREY);
    }
    let mut lines = vec![cell(&format!(" {}", fit_left(&crumb, w.saturating_sub(2))), w, hdr)];
    let list_h = h.saturating_sub(1).max(1);
    if v.cursor < v.offset {
        v.offset = v.cursor;
    }
    if v.cursor >= v.offset + list_h {
        v.offset = v.cursor + 1 - list_h;
    }
    let v: &DriveView = v;
    let rows = v.rows();
    if rows.is_empty() {
        let msg =
            if v.drive.last_scan.is_zero() { "  Not scanned yet – press r while the drive is connected" } else { "  (empty folder)" };
        lines.push(cell(msg, w, dim()));
        return lines;
    }
    let (size_w, date_w) = (9, 10);
    let mut name_w = w as isize - size_w - date_w - 5;
    let show_date = name_w >= 16;
    if !show_date {
        name_w = w as isize - size_w - 4;
    }
    let name_w = name_w.max(1) as usize;
    for (i, e) in rows.iter().enumerate().skip(v.offset) {
        if lines.len() >= h {
            break;
        }
        let mut name = e.name().to_string();
        let size = if e.is_dir {
            name.push('/');
            format::size(v.agg.get(&e.path).map(|g| g.bytes).unwrap_or(0))
        } else {
            format::size(e.size)
        };
        let mut text = format!(" {} {} {}", kind_icon(e), fit(&name, name_w), pad_left(&size, size_w as usize));
        if show_date {
            let ts = if e.taken != 0 { e.taken } else { e.mod_time };
            let d = if ts != 0 { organize::format_date(ts, "YYYY-MM-DD") } else { String::new() };
            text += &format!(" {}", fit(&d, date_w as usize));
        }
        let mut st = if e.is_dir { fg(Color::Cyan) } else { s() };
        if i == v.cursor {
            st = if active { rev() } else { sel_dim() };
        } else if !on {
            st = st.add_modifier(Modifier::DIM);
        }
        lines.push(cell(&text, w, st));
    }
    lines
}

fn render_results(a: &mut App, w: usize, h: usize) -> Vec<Line<'static>> {
    let mut title = format!(" Search: {}  ({})", a.res_query, format::int(a.res_total as i64));
    if a.res_total > a.results.len() {
        title += &format!(" showing first {}", format::int(a.results.len() as i64));
    }
    let mut lines = vec![cell(&title, w, bold())];
    let list_h = h.saturating_sub(1).max(1);
    if a.res_cur < a.res_off {
        a.res_off = a.res_cur;
    }
    if a.res_cur >= a.res_off + list_h {
        a.res_off = a.res_cur + 1 - list_h;
    }
    if a.results.is_empty() {
        lines.push(cell("  Nothing found.", w, dim()));
        lines.push(cell("  Try: ext:cr2 drive:archive date:2024-06 size>100mb online", w, dim()));
        return lines;
    }
    for (i, r) in a.results.iter().enumerate().skip(a.res_off) {
        if lines.len() >= h {
            break;
        }
        let icon = if r.online { "●" } else { "○" };
        let size = if r.entry.is_dir { String::new() } else { format::size(r.entry.size) };
        let p = if r.entry.is_dir { format!("{}/", r.entry.path) } else { r.entry.path.clone() };
        let text = format!(" {icon} {} {} {}", fit(&r.drive.label, 14), fit_left(&p, w.saturating_sub(30)), pad_left(&size, 9));
        let mut st = if r.online { s() } else { fg(GREY) };
        if i == a.res_cur {
            st = rev();
        }
        lines.push(cell(&text, w, st));
    }
    lines
}

fn render_help(w: usize, h: usize) -> Vec<Line<'static>> {
    const HELP: &[&str] = &[
        " KEYS",
        "",
        "  ↑ ↓ / j k     move           PgUp PgDn  page",
        "  Enter / →     open folder, open file in its usual app",
        "  ← / Backspace up one folder (to the drive list at the top)",
        "  Tab           switch between drives and files",
        "  /             search all drives (online and offline)",
        "  o             open file / folder      O  show in file manager",
        "  r             rescan drive            R  refresh drive list",
        "  L             rename drive label      W  set drive location",
        "  p             toggle preview panel",
        "  |             two panels side by side (Tab moves between them):",
        "                c copy to the other panel's folder · m move (same drive)",
        "                = compare the two selected files · u undo the last copy/move",
        "  q / Ctrl+C    quit",
        "",
        " SEARCH",
        "",
        "  smith wedding     words in the path      -proof  exclude",
        "  ext:jpg,cr2       extensions             type:raw  photo video doc",
        "  drive:archive     drive label            online / offline",
        "  size>100mb        size                   date:2024-06",
        "  camera:r5         camera model           dir / file",
        "",
        " Press any key to close",
    ];
    HELP.iter().take(h).map(|l| cell(l, w, s())).collect()
}

fn render_diff(a: &App, w: usize, h: usize) -> Vec<Line<'static>> {
    let mut out = vec![cell(&format!(" {}", a.diff_title), w, bold())];
    for (op, l) in a.diff_lines.iter().skip(a.diff_off) {
        if out.len() >= h {
            break;
        }
        let st = match op {
            '+' => fg(Color::Green),
            '-' => fg(Color::Red),
            '~' => dim(),
            _ => s(),
        };
        out.push(cell(&format!(" {l}"), w, st));
    }
    if a.diff_lines.is_empty() {
        out.push(cell("  (nothing to show line by line)", w, dim()));
    }
    out
}

/// An image as cols x rows cells of upper half blocks (two pixels per cell).
fn half_blocks(im: &image::RgbaImage, cols: usize, rows: usize) -> Vec<Line<'static>> {
    let (iw, ih) = (im.width() as usize, im.height() as usize);
    if cols < 1 || rows < 1 || iw == 0 || ih == 0 {
        return Vec::new();
    }
    let (mut pw, mut ph) = (cols, cols * ih / iw);
    if ph > rows * 2 {
        ph = rows * 2;
        pw = ph * iw / ih;
    }
    let (pw, ph) = (pw.max(1), ph.max(2));
    let small = media::resize_to(im, pw as u32, ph as u32);
    let mut lines = Vec::new();
    let mut y = 0;
    while y + 1 < ph {
        let mut spans = vec![Span::raw(" ")];
        for x in 0..pw {
            let t = small.get_pixel(x as u32, y as u32);
            let u = small.get_pixel(x as u32, y as u32 + 1);
            spans.push(Span::styled("▀", s().fg(Color::Rgb(t[0], t[1], t[2])).bg(Color::Rgb(u[0], u[1], u[2]))));
        }
        lines.push(Line::from(spans));
        y += 2;
    }
    lines
}

const TEXT_EXT: &[&str] = &[
    "txt", "md", "csv", "json", "xml", "yml", "yaml", "toml", "ini", "log", "go", "py", "js", "ts", "php", "html", "htm", "css", "sh",
    "rs", "c", "h", "java", "srt", "xmp", "conf",
];

fn text_preview(p: &std::path::Path, max: usize) -> Vec<String> {
    use std::io::Read;
    let Ok(mut f) = std::fs::File::open(p) else { return Vec::new() };
    let mut buf = vec![0u8; 4096];
    let n = f.read(&mut buf).unwrap_or(0);
    String::from_utf8_lossy(&buf[..n])
        .replace('\u{FFFD}', "?")
        .split('\n')
        .take(max)
        .map(|l| l.replace('\t', "    ").chars().filter(|c| !c.is_control()).collect())
        .collect()
}

fn render_preview(a: &mut App, w: usize, h: usize) -> Vec<Line<'static>> {
    let mut lines: Vec<Line<'static>> = Vec::new();
    macro_rules! add {
        ($t:expr, $st:expr) => {
            if lines.len() < h {
                lines.push(cell(&format!(" {}", $t), w, $st));
            }
        };
    }
    macro_rules! kv {
        ($k:expr, $v:expr) => {{
            let v: String = $v;
            if !v.is_empty() {
                add!(format!("{} {v}", fit($k, 10)), s());
            }
        }};
    }
    // Sidebar focused: the drive card.
    if a.mode == Mode::Browse && a.focus == Focus::Side {
        match a.side_sel() {
            Some(SideItem::Volume(v)) if v.mount_point == "~" => {
                add!("This computer – home folder", bold().fg(Color::Yellow));
                add!(format!("Only {} is scanned, not the rest of the system.", v.device), dim());
                add!("Nothing is written to this disk.", dim());
                add!("", s());
                add!("Press Enter to add it.", fg(Color::Green));
            }
            Some(SideItem::Volume(v)) => {
                add!(v.display(), bold().fg(Color::Yellow));
                add!("Connected, not in the catalog yet", dim());
                add!("", s());
                kv!("Mounted", v.mount_point.clone());
                kv!("Size", format::usize_fmt(v.capacity));
                kv!("Free", format::usize_fmt(v.free));
                kv!("FS", v.fs_type.clone());
                kv!("UUID", v.uuid.clone());
                add!("", s());
                add!("Press Enter to add it and scan its files.", fg(Color::Green));
                add!(format!("A small hidden {MARKER_NAME} file is written"), dim());
                add!("so the drive is recognised later.", dim());
            }
            Some(SideItem::Drive(d)) => {
                let vol = a.online.get(&d.id).cloned();
                add!(d.label.clone(), bold());
                match &vol {
                    Some(v) => add!(format!("● connected at {}", v.mount_point), fg(Color::Green)),
                    None => add!(format!("○ offline · last seen {}", format::ago(d.last_seen.0)), fg(GREY)),
                }
                add!("", s());
                kv!("Location", d.location.clone());
                kv!("Role", d.role.clone());
                kv!("Files", format::int(d.file_count));
                kv!("Catalog", format::usize_fmt(d.total_bytes));
                kv!("Capacity", format::usize_fmt(d.capacity));
                if let Some(v) = vol.as_ref().filter(|v| v.capacity > 0) {
                    kv!("Free", format::usize_fmt(v.free));
                }
                kv!("FS", d.fs_type.clone());
                kv!("Scanned", format::ago(d.last_scan.0));
                if !d.scan_root.is_empty() {
                    kv!("Folder", d.scan_root.clone());
                }
                let mut ident = "fingerprint".to_string();
                if !d.uuid.is_empty() {
                    ident += &format!(" (UUID {})", d.uuid);
                } else if !d.hardware_id.is_empty() {
                    ident += &format!(" ({})", d.hardware_id);
                }
                if d.has_marker {
                    ident = format!("{MARKER_NAME} marker");
                }
                kv!("Identity", ident);
                kv!("ID", d.id.clone());
                if !d.notes.is_empty() {
                    add!("", s());
                    add!(d.notes.clone(), dim());
                }
                if let Some((im, _)) = a.thumb_for(&d, &Entry { is_dir: true, ..Default::default() }) {
                    add!("", s());
                    let room = h.saturating_sub(lines.len() + 1);
                    lines.extend(half_blocks(&im, w.saturating_sub(2), room));
                }
            }
            _ => {}
        }
        lines.truncate(h);
        return lines;
    }
    let (d, e) = match a.mode {
        Mode::Results => match a.hit() {
            Some(r) => (r.drive, r.entry),
            None => return lines,
        },
        _ => match a.left().and_then(|v| v.selected().map(|e| (v.drive.clone(), e))) {
            Some(x) => x,
            None => return lines,
        },
    };
    let on = a.online.contains_key(&d.id);
    add!(if e.is_dir { format!("{}/", e.name()) } else { e.name().to_string() }, bold());
    if on {
        add!(format!("● {}", d.label), fg(Color::Green));
    } else {
        let loc = if d.location.is_empty() { String::new() } else { format!(" · {}", d.location) };
        add!(format!("○ {} (offline{loc})", d.label), fg(GREY));
    }
    add!("", s());
    if e.is_dir {
        if let Some(v) = a.views.get(&d.id) {
            let g = v.agg.get(&e.path).copied().unwrap_or_default();
            kv!("Contents", format!("{} files, {}", format::int(g.files), format::size(g.bytes)));
            let dirs = v.children.get(&e.path).map(|k| k.iter().filter(|x| x.is_dir).count()).unwrap_or(0);
            kv!("Folders", format::int(dirs as i64));
        }
    } else {
        kv!("Size", format::size(e.size));
        kv!("Kind", media::kind_of(&e.ext()).as_str().to_string());
    }
    if e.created != 0 {
        kv!("Created", date(e.created));
    }
    kv!("Modified", date(e.mod_time));
    if e.taken != 0 {
        kv!("Taken", date(e.taken));
    }
    kv!("Camera", e.camera.clone());
    kv!("Path", fit_left(&e.path, w.saturating_sub(13)));
    let cps = a.copies_of(&d.id, &e);
    if !cps.is_empty() {
        add!("", s());
        add!(format!("Copies elsewhere: {}", cps.len()), fg(Color::Yellow));
        for (i, (dr, p)) in cps.iter().enumerate() {
            if i >= 4 {
                add!(format!("  … and {} more", cps.len() - 4), dim());
                break;
            }
            let label = a.store.drive(dr).map(|x| x.label).unwrap_or_else(|| dr.clone());
            let room = w.saturating_sub(label.chars().count() + 6);
            add!(format!("  {label}: {}", fit_left(p, room)), dim());
        }
    }
    if let Some((im, note)) = a.thumb_for(&d, &e) {
        add!("", s());
        if !note.is_empty() {
            add!(note, dim());
        }
        let room = h.saturating_sub(lines.len());
        lines.extend(half_blocks(&im, w.saturating_sub(2), room));
        lines.truncate(h);
        return lines;
    }
    if !e.is_dir && on && TEXT_EXT.contains(&e.ext().as_str()) {
        if let Some(p) = a.abs_path(&d, &e.path) {
            add!("", s());
            for l in text_preview(&p, h.saturating_sub(lines.len())) {
                add!(fit(&l, w.saturating_sub(2)), dim());
            }
        }
    }
    if !on && !e.is_dir && media::is_photo(&e.ext()) {
        add!("", s());
        add!("No preview saved. Rescan with", dim());
        add!("`drive-atlas scan --thumbs all` to keep one.", dim());
    }
    lines.truncate(h);
    lines
}
