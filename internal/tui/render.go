package tui

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
)

// cell pads/truncates plain text to w cells and wraps it in a style.
func cell(text string, w int, style string) string {
	if w <= 0 {
		return ""
	}
	if style == "" {
		return format.Fit(text, w)
	}
	return style + format.Fit(text, w) + cReset
}

func (a *app) render() {
	a.w, a.h = term.Size()
	w, h := a.w, a.h
	if w < 40 || h < 8 {
		os.Stdout.WriteString("\x1b[H\x1b[2J" + "Terminal too small")
		return
	}
	bodyH := h - 2

	sw := w / 4
	if sw < 22 {
		sw = 22
	}
	if sw > 34 {
		sw = 34
	}
	pw := 0
	if a.preview && w >= 90 && a.mode != "help" && !a.dual {
		pw = w * 34 / 100
		if pw > 56 {
			pw = 56
		}
	}
	fw := w - sw - 1
	if pw > 0 {
		fw -= pw + 1
	}

	side := a.renderSide(sw, bodyH)
	var mid []string
	switch {
	case a.mode == "results":
		mid = a.renderResults(fw, bodyH)
	case a.mode == "help":
		mid = renderHelp(fw, bodyH)
	case a.mode == "diff":
		mid = a.renderDiff(fw, bodyH)
	case a.dual:
		lw := (fw - 1) / 2
		left := a.renderPanel(a.cur, a.focus == 1, lw, bodyH)
		right := a.renderPanel(a.right, a.focus == 2, fw-1-lw, bodyH)
		for i := 0; i < bodyH; i++ {
			mid = append(mid, lineAt(left, i, lw)+cGrey+"│"+cReset+lineAt(right, i, fw-1-lw))
		}
	default:
		mid = a.renderFiles(fw, bodyH)
	}
	var prev []string
	if pw > 0 {
		prev = a.renderPreview(pw, bodyH)
	}

	var sb strings.Builder
	sb.WriteString("\x1b[H")
	sb.WriteString(a.titleBar(w))
	sb.WriteString("\r\n")
	sep := cGrey + "│" + cReset
	for i := 0; i < bodyH; i++ {
		sb.WriteString(lineAt(side, i, sw))
		sb.WriteString(sep)
		sb.WriteString(lineAt(mid, i, fw))
		if pw > 0 {
			sb.WriteString(sep)
			sb.WriteString(lineAt(prev, i, pw))
		}
		sb.WriteString(cReset + "\r\n")
	}
	sb.WriteString(a.statusBar(w))
	os.Stdout.WriteString(sb.String())
}

func lineAt(lines []string, i, w int) string {
	if i < len(lines) {
		return lines[i]
	}
	return strings.Repeat(" ", w)
}

func (a *app) titleBar(w int) string {
	on := len(a.online)
	off := len(a.drives) - on
	right := fmt.Sprintf("%d online · %d offline ", on, off)
	left := " Drive Atlas"
	gap := w - utf8.RuneCountInString(left) - utf8.RuneCountInString(right)
	if gap < 1 {
		return cell(left, w, cTitle)
	}
	return cTitle + left + strings.Repeat(" ", gap) + right + cReset
}

func (a *app) statusBar(w int) string {
	if a.mode == "input" {
		s := " " + a.inputPrompt + a.input
		return cell(s+"▏", w, cBold)
	}
	s := a.status
	if s == "" {
		s = hints(a)
	}
	return cell(" "+s, w, cDim)
}

func hints(a *app) string {
	switch a.mode {
	case "results":
		return "Enter go to · o open · / new search · Esc back"
	}
	if a.mode == "diff" {
		return "↑ ↓ scroll · Esc back"
	}
	if a.focus == 0 {
		if a.dual {
			return "Enter open the drive in the " + map[bool]string{true: "right", false: "left"}[a.sideTarget == 2] + " panel · Tab panels · | one panel · q quit"
		}
		return "Enter browse/add · r rescan · L label · W location · / search · | two panels · ? help · q quit"
	}
	if a.dual {
		return "c copy → other panel · m move · = compare · u undo · Tab switch · | one panel · ? help"
	}
	return "Enter open · ← back · o open · O show in folder · r rescan · / search · p preview · | two panels · ? help"
}

// ---------- sidebar ----------

func (a *app) renderSide(w, h int) []string {
	lines := make([]string, 0, h)
	if len(a.items) == 0 {
		lines = append(lines, cell(" No drives yet", w, cDim))
		lines = append(lines, cell(" Plug one in or run", w, cDim))
		lines = append(lines, cell("   drive-atlas add <path>", w, cDim))
		return lines
	}
	start := 0
	if a.side >= h {
		start = a.side - h + 1
	}
	for i := start; i < len(a.items) && len(lines) < h; i++ {
		it := a.items[i]
		sel := i == a.side
		style := ""
		if sel {
			if a.focus == 0 {
				style = cRev
			} else {
				style = cSelDim
			}
		}
		switch {
		case it.header != "":
			lines = append(lines, cell(" "+it.header, w, cBold+cBlue))
		case it.drive != nil:
			d := it.drive
			_, on := a.online[d.ID]
			icon, iconStyle := "○", cGrey
			if on {
				icon, iconStyle = "●", cGreen
			}
			if style == "" {
				label := cell(d.Label, w-3, "")
				if !on {
					label = cGrey + label + cReset
				}
				lines = append(lines, " "+iconStyle+icon+cReset+" "+label)
			} else {
				lines = append(lines, style+" "+icon+" "+format.Fit(d.Label, w-3)+cReset)
			}
		case it.volume != nil:
			lines = append(lines, cell(" + "+it.volume.Display(), w, style+cYellow))
		}
	}
	return lines
}

// ---------- file panel ----------

func (a *app) renderFiles(w, h int) []string { return a.renderPanel(a.cur, a.focus == 1, w, h) }

func (a *app) renderPanel(v *driveView, active bool, w, h int) []string {
	if v == nil {
		return []string{
			cell("", w, ""),
			cell("  Pick a drive on the left and press Enter.", w, ""),
			cell("", w, ""),
			cell("  ● connected   ○ offline (still browsable)", w, cDim),
			cell("  + connected but not added yet", w, cDim),
		}
	}
	_, on := a.online[v.drive.ID]
	crumb := v.drive.Label + ":/" + v.cwd
	hdrStyle := cBold
	if !on {
		crumb += "  (offline)"
		hdrStyle = cBold + cGrey
	}
	lines := []string{cell(" "+format.FitLeft(crumb, w-2), w, hdrStyle)}
	rows := v.rows()
	listH := h - 1
	if v.cursor < v.offset {
		v.offset = v.cursor
	}
	if v.cursor >= v.offset+listH {
		v.offset = v.cursor - listH + 1
	}
	if len(rows) == 0 {
		msg := "  (empty folder)"
		if v.drive.LastScan.IsZero() {
			msg = "  Not scanned yet – press r while the drive is connected"
		}
		return append(lines, cell(msg, w, cDim))
	}
	sizeW, dateW := 9, 10
	nameW := w - sizeW - dateW - 5
	showDate := nameW >= 16
	if !showDate {
		nameW = w - sizeW - 4
	}
	for i := v.offset; i < len(rows) && len(lines) < h; i++ {
		e := rows[i]
		icon := kindIcon(e)
		name := e.Name()
		var size string
		if e.IsDir {
			g := v.agg[e.Path]
			size = format.Size(g.bytes)
			name += "/"
		} else {
			size = format.Size(e.Size)
		}
		date := ""
		if showDate {
			ts := e.Taken
			if ts == 0 {
				ts = e.ModTime
			}
			if ts != 0 {
				date = time.Unix(ts, 0).Format("2006-01-02")
			}
		}
		text := " " + icon + " " + format.Fit(name, nameW) + " " + format.PadLeft(size, sizeW)
		if showDate {
			text += " " + format.Fit(date, dateW)
		}
		style := ""
		if e.IsDir {
			style = cCyan
		}
		if i == v.cursor {
			if active {
				style = cRev
			} else {
				style = cSelDim
			}
		} else if !on {
			style += cDim
		}
		lines = append(lines, cell(text, w, style))
	}
	return lines
}

func kindIcon(e catalog.Entry) string {
	if e.IsDir {
		return "▸"
	}
	switch media.KindOf(e.Ext()) {
	case media.KindImage:
		return "◩"
	case media.KindRaw:
		return "◪"
	case media.KindVideo:
		return "▶"
	case media.KindAudio:
		return "♪"
	case media.KindDoc:
		return "≡"
	case media.KindArchive:
		return "▤"
	}
	return "·"
}

// ---------- results ----------

func (a *app) renderResults(w, h int) []string {
	title := fmt.Sprintf(" Search: %s  (%s)", a.resQuery, format.Int(a.resTotal))
	if a.resTotal > len(a.results) {
		title += fmt.Sprintf(" showing first %s", format.Int(len(a.results)))
	}
	lines := []string{cell(title, w, cBold)}
	listH := h - 1
	if a.resCur < a.resOff {
		a.resOff = a.resCur
	}
	if a.resCur >= a.resOff+listH {
		a.resOff = a.resCur - listH + 1
	}
	if len(a.results) == 0 {
		return append(lines,
			cell("  Nothing found.", w, cDim),
			cell("  Try: ext:cr2 drive:archive date:2024-06 size>100mb online", w, cDim))
	}
	for i := a.resOff; i < len(a.results) && len(lines) < h; i++ {
		r := a.results[i]
		icon := "○"
		if r.Online {
			icon = "●"
		}
		lab := format.Fit(r.Drive.Label, 14)
		size := ""
		if !r.Entry.IsDir {
			size = format.Size(r.Entry.Size)
		}
		p := r.Entry.Path
		if r.Entry.IsDir {
			p += "/"
		}
		text := " " + icon + " " + lab + " " + format.FitLeft(p, w-30) + " " + format.PadLeft(size, 9)
		style := ""
		if !r.Online {
			style = cGrey
		}
		if i == a.resCur {
			style = cRev
		}
		lines = append(lines, cell(text, w, style))
	}
	return lines
}

func renderHelp(w, h int) []string {
	help := []string{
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
	}
	var out []string
	for _, l := range help {
		if len(out) >= h {
			break
		}
		out = append(out, cell(l, w, ""))
	}
	return out
}

// ---------- preview ----------

func (a *app) renderPreview(w, h int) []string {
	var lines []string
	add := func(s, style string) {
		if len(lines) < h {
			lines = append(lines, cell(" "+s, w, style))
		}
	}
	kv := func(k, val string) {
		if val != "" {
			add(format.Fit(k, 10)+" "+val, "")
		}
	}

	// Sidebar focused: show the drive card.
	if a.mode == "browse" && a.focus == 0 {
		it := a.sideSel()
		if it == nil {
			return nil
		}
		if it.volume != nil && it.volume.MountPoint == "~" {
			add("This computer – home folder", cBold+cYellow)
			add("Only "+it.volume.Device+" is scanned, not the rest of the system.", cDim)
			add("Nothing is written to this disk.", cDim)
			add("", "")
			add("Press Enter to add it.", cGreen)
			return lines
		}
		if it.volume != nil {
			v := it.volume
			add(v.Display(), cBold+cYellow)
			add("Connected, not in the catalog yet", cDim)
			add("", "")
			kv("Mounted", v.MountPoint)
			kv("Size", format.USize(v.Capacity))
			kv("Free", format.USize(v.Free))
			kv("FS", v.FSType)
			kv("UUID", v.UUID)
			add("", "")
			add("Press Enter to add it and scan its files.", cGreen)
			add("A small hidden "+drives.MarkerName+" file is written", cDim)
			add("so the drive is recognised later.", cDim)
			return lines
		}
		if it.drive == nil {
			return nil
		}
		d := *it.drive
		vol, on := a.online[d.ID]
		add(d.Label, cBold)
		if on {
			add("● connected at "+vol.MountPoint, cGreen)
		} else {
			add("○ offline · last seen "+format.Ago(d.LastSeen), cGrey)
		}
		add("", "")
		kv("Location", d.Location)
		kv("Role", d.Role)
		kv("Files", format.Int(d.FileCount))
		kv("Catalog", format.USize(d.TotalBytes))
		kv("Capacity", format.USize(d.Capacity))
		if on && vol.Capacity > 0 {
			kv("Free", format.USize(vol.Free))
		}
		kv("FS", d.FSType)
		kv("Scanned", format.Ago(d.LastScan))
		if d.ScanRoot != "" {
			kv("Folder", d.ScanRoot)
		}
		ident := "fingerprint"
		if d.UUID != "" {
			ident += " (UUID " + d.UUID + ")"
		} else if d.HardwareID != "" {
			ident += " (" + d.HardwareID + ")"
		}
		if d.HasMarker {
			ident = drives.MarkerName + " marker"
		}
		kv("Identity", ident)
		kv("ID", d.ID)
		if d.Notes != "" {
			add("", "")
			add(d.Notes, cDim)
		}
		if im, _ := a.thumbFor(d, catalog.Entry{Path: "", IsDir: true}); im != nil {
			add("", "")
			for _, l := range halfBlocks(im, w-2, h-len(lines)-1) {
				if len(lines) < h {
					lines = append(lines, " "+l+" ")
				}
			}
		}
		return lines
	}

	var d catalog.Drive
	var e catalog.Entry
	var ok bool
	switch a.mode {
	case "results":
		if r, has := a.hit(); has {
			d, e, ok = r.Drive, r.Entry, true
		}
	default:
		if a.cur != nil {
			d = a.cur.drive
			e, ok = a.cur.selected()
		}
	}
	if !ok {
		return nil
	}
	_, on := a.online[d.ID]
	name := e.Name()
	if e.IsDir {
		name += "/"
	}
	add(name, cBold)
	if on {
		add("● "+d.Label, cGreen)
	} else {
		loc := ""
		if d.Location != "" {
			loc = " · " + d.Location
		}
		add("○ "+d.Label+" (offline"+loc+")", cGrey)
	}
	add("", "")
	if e.IsDir {
		if v, okv := a.views[d.ID]; okv {
			g := v.agg[e.Path]
			kv("Contents", format.Int(g.files)+" files, "+format.Size(g.bytes))
			kv("Folders", format.Int(countDirs(v.children[e.Path])))
		}
	} else {
		kv("Size", format.Size(e.Size))
		kv("Kind", string(media.KindOf(e.Ext())))
	}
	if e.Created != 0 {
		kv("Created", format.Date(e.Created))
	}
	kv("Modified", format.Date(e.ModTime))
	if e.Taken != 0 {
		kv("Taken", format.Date(e.Taken))
	}
	kv("Camera", e.Camera)
	kv("Path", format.FitLeft(e.Path, w-13))

	if cps := a.copiesOf(d.ID, e); len(cps) > 0 {
		add("", "")
		add(fmt.Sprintf("Copies elsewhere: %d", len(cps)), cYellow)
		for i, c := range cps {
			if i >= 4 {
				add(fmt.Sprintf("  … and %d more", len(cps)-4), cDim)
				break
			}
			label := c.drive
			if dd, okd := a.store.Drive(c.drive); okd {
				label = dd.Label
			}
			add("  "+label+": "+format.FitLeft(c.path, w-len(label)-6), cDim)
		}
	}

	// Picture.
	if im, note := a.thumbFor(d, e); im != nil {
		add("", "")
		if note != "" {
			add(note, cDim)
		}
		for _, l := range halfBlocks(im, w-2, h-len(lines)) {
			if len(lines) < h {
				lines = append(lines, " "+l+" ")
			}
		}
		return lines
	}
	// Text preview for small text files on connected drives.
	if !e.IsDir && on && isTextExt(e.Ext()) {
		if p, okp := a.absPath(d, e.Path); okp {
			add("", "")
			for _, l := range textPreview(p, h-len(lines)) {
				add(format.Fit(l, w-2), cDim)
			}
		}
	}
	if !on && !e.IsDir && media.IsPhoto(e.Ext()) {
		add("", "")
		add("No preview saved. Rescan with", cDim)
		add("`drive-atlas scan --thumbs all` to keep one.", cDim)
	}
	return lines
}

func countDirs(es []catalog.Entry) int {
	n := 0
	for _, e := range es {
		if e.IsDir {
			n++
		}
	}
	return n
}

func isTextExt(ext string) bool {
	switch ext {
	case "txt", "md", "csv", "json", "xml", "yml", "yaml", "toml", "ini", "log", "go", "py", "js", "ts",
		"php", "html", "htm", "css", "sh", "rs", "c", "h", "java", "srt", "xmp", "conf":
		return true
	}
	return false
}

func textPreview(p string, max int) []string {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	s := strings.ToValidUTF8(string(buf[:n]), "?")
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if len(out) >= max {
			break
		}
		l = strings.ReplaceAll(l, "\t", "    ")
		l = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, l)
		out = append(out, l)
	}
	return out
}
