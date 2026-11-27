// Package tui is the interactive terminal interface of Drive Atlas:
// a drive sidebar (online and offline drives), a file panel that browses the
// catalog, and a preview panel with metadata, thumbnails and copies.
package tui

import (
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/diskcheck"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/opener"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/scan"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
)

const (
	cReset  = "\x1b[0m"
	cBold   = "\x1b[1m"
	cDim    = "\x1b[2m"
	cRev    = "\x1b[7m"
	cSelDim = "\x1b[48;5;238m"
	cGreen  = "\x1b[32m"
	cGrey   = "\x1b[90m"
	cCyan   = "\x1b[36m"
	cYellow = "\x1b[33m"
	cRed    = "\x1b[31m"
	cBlue   = "\x1b[34m"
	cTitle  = "\x1b[1;37;44m"
)

type sideItem struct {
	drive  *catalog.Drive
	volume *drives.Volume // connected but not catalogued
	header string
}

type agg struct {
	files int
	bytes int64
}

type driveView struct {
	drive    catalog.Drive
	children map[string][]catalog.Entry
	agg      map[string]agg
	cwd      string
	cursor   int
	offset   int
	memory   map[string]int // cursor position per folder
}

type loc struct {
	drive string
	path  string
}

type scanEvent struct {
	health  string // a finished health check, shown in the status line
	driveID string
	prog    *scan.Progress
	done    *scan.Result
	err     error
}

type app struct {
	store *catalog.Store
	w, h  int

	drives  []catalog.Drive
	online  map[string]drives.Volume
	unknown []drives.Volume
	items   []sideItem
	side    int
	focus   int // 0 = sidebar, 1 = files

	views map[string]*driveView
	cur   *driveView

	mode        string // "browse", "input", "results", "help"
	input       string
	inputPrompt string
	inputDone   func(string)

	results  []query.Hit
	resTotal int
	resCur   int
	resOff   int
	resQuery string

	status   string
	statusAt time.Time
	preview  bool

	// Two panels side by side.
	dual       bool
	right      *driveView
	sideTarget int // panel the sidebar opens drives into (1 left, 2 right)
	lastPlan   string
	diffTitle  string
	diffLines  []string
	diffOff    int

	thumbs      map[string]image.Image
	copies      map[string][]loc
	scanning    string
	events      chan scanEvent
	connectedAt map[string]time.Time
	watcher     drives.Watcher
	quit        bool
	mu          sync.Mutex
}

// Run starts the interactive interface.
func Run(store *catalog.Store) error {
	if !term.IsTerminal() {
		return fmt.Errorf("not a terminal; try `drive-atlas drives` or `drive-atlas search …`")
	}
	st, err := term.MakeRaw()
	if err != nil {
		return err
	}
	out := os.Stdout
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l") // alternate screen, hide cursor
	defer func() {
		fmt.Fprint(out, "\x1b[0m\x1b[?25h\x1b[?1049l")
		st.Restore()
	}()

	a := &app{
		store:       store,
		views:       map[string]*driveView{},
		mode:        "browse",
		preview:     true,
		thumbs:      map[string]image.Image{},
		events:      make(chan scanEvent, 64),
		connectedAt: map[string]time.Time{},
	}
	a.refreshDrives(true)
	_, _, _ = a.watcher.Poll() // remember the starting set of volumes
	a.setStatus("Welcome! ↑↓ move · Enter open · Tab switch panel · / search · ? help · q quit")

	keys := make(chan string, 64)
	go term.ReadKeys(keys)
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	resize := time.NewTicker(400 * time.Millisecond)
	defer resize.Stop()

	a.render()
	for !a.quit {
		select {
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			a.key(k)
		case ev := <-a.events:
			if ev.health != "" {
				a.setStatus(ev.health)
				break
			}
			a.scanEvent(ev)
		case <-poll.C:
			a.pollDrives()
		case <-resize.C:
			w, h := term.Size()
			if w == a.w && h == a.h && !a.statusExpired() {
				continue
			}
		}
		a.render()
	}
	return nil
}

// ---------- state ----------

func (a *app) setStatus(s string) { a.status, a.statusAt = s, time.Now() }

func (a *app) statusExpired() bool {
	if a.status != "" && time.Since(a.statusAt) > 8*time.Second && a.scanning == "" {
		a.status = ""
		return true
	}
	return false
}

func (a *app) refreshDrives(touch bool) {
	online, matches, err := drives.Connected(a.store)
	if err != nil {
		a.setStatus("Could not list drives: " + err.Error())
		online = map[string]drives.Volume{}
	}
	if touch {
		drives.TouchConnected(a.store, matches)
	}
	a.online = online
	a.unknown = nil
	if home, err := drives.HomeDir(); err == nil && !drives.HomeCatalogued(a.store) {
		// The computer's own disk is offered only as the home folder.
		v := drives.FolderVolume(home)
		v.MountPoint, v.Label, v.Device = "~", "This computer – home folder", home
		a.unknown = append(a.unknown, v)
	}
	for _, m := range matches {
		if m.Drive == nil && !drives.OwnDisk(m.Volume) {
			a.unknown = append(a.unknown, m.Volume)
		}
	}
	a.drives = a.store.Drives()
	// Online drives first, then offline, each alphabetical.
	sort.SliceStable(a.drives, func(i, j int) bool {
		_, oi := a.online[a.drives[i].ID]
		_, oj := a.online[a.drives[j].ID]
		return oi && !oj
	})
	var sel string
	if a.side >= 0 && a.side < len(a.items) {
		if it := a.items[a.side]; it.drive != nil {
			sel = it.drive.ID
		} else if it.volume != nil {
			sel = "vol:" + it.volume.MountPoint
		}
	}
	a.items = nil
	if len(a.drives) > 0 {
		a.items = append(a.items, sideItem{header: "DRIVES"})
	}
	for i := range a.drives {
		a.items = append(a.items, sideItem{drive: &a.drives[i]})
	}
	if len(a.unknown) > 0 {
		a.items = append(a.items, sideItem{header: "CONNECTED, NOT ADDED"})
		for i := range a.unknown {
			a.items = append(a.items, sideItem{volume: &a.unknown[i]})
		}
	}
	a.side = -1
	for i, it := range a.items {
		if (it.drive != nil && it.drive.ID == sel) || (it.volume != nil && "vol:"+it.volume.MountPoint == sel) {
			a.side = i
		}
	}
	if a.side < 0 {
		a.side = a.nextSelectable(0, 1)
	}
	if a.cur != nil {
		if d, ok := a.store.Drive(a.cur.drive.ID); ok {
			a.cur.drive = d
		}
	}
}

func (a *app) nextSelectable(from, dir int) int {
	for i := from; i >= 0 && i < len(a.items); i += dir {
		if a.items[i].header == "" {
			return i
		}
	}
	return -1
}

func (a *app) pollDrives() {
	evs, _, err := a.watcher.Poll()
	if err != nil || len(evs) == 0 {
		return
	}
	a.refreshDrives(true)
	var msgs []string
	for _, e := range evs {
		name := e.Volume.Display()
		for _, d := range a.drives {
			if v, ok := a.online[d.ID]; ok && v.MountPoint == e.Volume.MountPoint {
				name = d.Label
			}
		}
		if e.Connected {
			msgs = append(msgs, "🔌 connected: "+name)
			for _, d := range a.drives {
				if v, ok := a.online[d.ID]; ok && v.MountPoint == e.Volume.MountPoint {
					a.connectedAt[d.ID] = time.Now()
					d, v, ch := d, v, a.events
					go func() {
						if r, checked := diskcheck.OnConnect(a.store, d, v); checked {
							ch <- scanEvent{health: diskcheck.Icon(r.Level) + " " + d.Label + " health: " + r.Summary + "  (drive-atlas health history " + d.Label + ")"}
						}
					}()
				}
			}
			// Bring the catalog of a known drive up to date in the background.
			for _, d := range a.drives {
				if v, ok := a.online[d.ID]; ok && v.MountPoint == e.Volume.MountPoint &&
					!d.NoAutoSync && d.Role != "system" && d.Folder == "" && !d.LastScan.IsZero() && a.scanning == "" {
					a.startScan(d)
				}
			}
		} else {
			msgs = append(msgs, "⏏ disconnected: "+name+" (still browsable offline)")
			for _, d := range a.drives {
				if since, ok := a.connectedAt[d.ID]; ok {
					if _, still := a.online[d.ID]; !still {
						delete(a.connectedAt, d.ID)
						go diskcheck.OnDisconnect(a.store, d.ID, since)
					}
				}
			}
		}
	}
	a.copies = nil
	a.setStatus(strings.Join(msgs, " · "))
}

func (a *app) view(d catalog.Drive) *driveView {
	if v, ok := a.views[d.ID]; ok {
		v.drive = d
		return v
	}
	v := &driveView{drive: d, memory: map[string]int{}}
	a.loadView(v)
	a.views[d.ID] = v
	return v
}

func (a *app) loadView(v *driveView) {
	es, err := a.store.Entries(v.drive.ID)
	if err != nil {
		a.setStatus("Error reading catalog: " + err.Error())
	}
	v.children = map[string][]catalog.Entry{}
	v.agg = map[string]agg{}
	seenDir := map[string]bool{}
	for _, e := range es {
		if e.IsDir {
			seenDir[e.Path] = true
		}
	}
	for _, e := range es {
		parent := e.Dir()
		v.children[parent] = append(v.children[parent], e)
		// Make sure intermediate folders exist even if not recorded.
		for p := parent; p != "" && !seenDir[p]; p = dirOf(p) {
			seenDir[p] = true
			v.children[dirOf(p)] = append(v.children[dirOf(p)], catalog.Entry{Path: p, IsDir: true})
		}
		if !e.IsDir {
			for p := parent; ; p = dirOf(p) {
				g := v.agg[p]
				g.files++
				g.bytes += e.Size
				v.agg[p] = g
				if p == "" {
					break
				}
			}
		}
	}
	for _, kids := range v.children {
		sort.Slice(kids, func(i, j int) bool {
			if kids[i].IsDir != kids[j].IsDir {
				return kids[i].IsDir
			}
			return strings.ToLower(kids[i].Name()) < strings.ToLower(kids[j].Name())
		})
	}
	if _, ok := v.children[v.cwd]; !ok && v.cwd != "" {
		v.cwd = ""
	}
	v.clamp()
}

func dirOf(p string) string {
	d := path.Dir(p)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

func (v *driveView) rows() []catalog.Entry { return v.children[v.cwd] }

func (v *driveView) clamp() {
	n := len(v.rows())
	if v.cursor >= n {
		v.cursor = n - 1
	}
	if v.cursor < 0 {
		v.cursor = 0
	}
}

func (v *driveView) selected() (catalog.Entry, bool) {
	r := v.rows()
	if v.cursor < 0 || v.cursor >= len(r) {
		return catalog.Entry{}, false
	}
	return r[v.cursor], true
}

func (v *driveView) enter(dir string) {
	v.memory[v.cwd] = v.cursor
	v.cwd = dir
	v.cursor = v.memory[dir]
	v.offset = 0
	v.clamp()
}

func (v *driveView) up() bool {
	if v.cwd == "" {
		return false
	}
	from := v.cwd
	v.memory[v.cwd] = v.cursor
	v.cwd = dirOf(v.cwd)
	v.cursor = 0
	for i, e := range v.rows() {
		if e.Path == from {
			v.cursor = i
		}
	}
	v.offset = 0
	return true
}

func (a *app) absPath(d catalog.Drive, rel string) (string, bool) {
	vol, ok := a.online[d.ID]
	if !ok {
		return "", false
	}
	return filepath.Join(vol.MountPoint, filepath.FromSlash(d.ScanRoot), filepath.FromSlash(rel)), true
}

func (a *app) offlineMsg(d catalog.Drive) string {
	s := fmt.Sprintf("⚠ %s is offline – connect it to open files", d.Label)
	if d.Location != "" {
		s += " (location: " + d.Location + ")"
	}
	return s
}

// ---------- keys ----------

func (a *app) key(k string) {
	if k == term.KeyCtrlC {
		a.quit = true
		return
	}
	switch a.mode {
	case "input":
		a.keyInput(k)
		return
	case "help":
		a.mode = "browse"
		return
	case "diff":
		a.keyDiff(k)
		return
	case "results":
		a.keyResults(k)
		return
	}
	switch k {
	case "q":
		a.quit = true
	case "?":
		a.mode = "help"
	case "/":
		a.startInput("Search: ", a.resQuery, a.runSearch)
	case term.KeyTab, term.KeyBackTab:
		a.nextFocus(k == term.KeyBackTab)
	case "|":
		a.toggleDual()
	case "p":
		a.preview = !a.preview
	case "R":
		a.refreshDrives(true)
		a.setStatus("Drive list refreshed")
	default:
		switch a.focus {
		case 0:
			a.keySide(k)
		case 2:
			a.keyPanel(a.right, k)
		default:
			a.keyPanel(a.cur, k)
		}
	}
}

func (a *app) keySide(k string) {
	switch k {
	case term.KeyUp, "k":
		if n := a.nextSelectable(a.side-1, -1); n >= 0 {
			a.side = n
		}
	case term.KeyDown, "j":
		if n := a.nextSelectable(a.side+1, 1); n >= 0 {
			a.side = n
		}
	case term.KeyHome, "g":
		a.side = a.nextSelectable(0, 1)
	case term.KeyEnd, "G":
		a.side = a.nextSelectable(len(a.items)-1, -1)
	case term.KeyEnter, term.KeyRight, "l":
		it := a.sideSel()
		if it == nil {
			return
		}
		if it.drive != nil && a.dual && a.sideTarget == 2 {
			a.right = a.newView(*it.drive)
			a.focus = 2
		} else if it.drive != nil {
			a.cur = a.view(*it.drive)
			a.focus = 1
			if it.drive.LastScan.IsZero() {
				a.setStatus("This drive has not been scanned yet – press r to scan it")
			}
		} else if it.volume != nil {
			a.addVolume(*it.volume)
		}
	case "r":
		if it := a.sideSel(); it != nil && it.drive != nil {
			a.startScan(*it.drive)
		}
	case "L":
		if it := a.sideSel(); it != nil && it.drive != nil {
			a.promptLabel(*it.drive)
		}
	case "W":
		if it := a.sideSel(); it != nil && it.drive != nil {
			a.promptLocation(*it.drive)
		}
	case "o":
		if it := a.sideSel(); it != nil && it.drive != nil {
			if p, ok := a.absPath(*it.drive, ""); ok {
				_ = opener.Open(p)
			} else {
				a.setStatus(a.offlineMsg(*it.drive))
			}
		}
	}
}

func (a *app) sideSel() *sideItem {
	if a.side < 0 || a.side >= len(a.items) {
		return nil
	}
	return &a.items[a.side]
}

func (a *app) pageSize() int {
	n := a.h - 4
	if n < 1 {
		n = 1
	}
	return n
}

func (a *app) keyFiles(k string) { a.keyPanel(a.cur, k) }

func (a *app) keyPanel(v *driveView, k string) {
	if v == nil {
		a.sideTarget = a.focus
		a.focus = 0
		return
	}
	if a.dual && a.dualKey(v, k) {
		return
	}
	n := len(v.rows())
	switch k {
	case term.KeyUp, "k":
		v.cursor--
	case term.KeyDown, "j":
		v.cursor++
	case term.KeyPgUp:
		v.cursor -= a.pageSize()
	case term.KeyPgDn:
		v.cursor += a.pageSize()
	case term.KeyHome, "g":
		v.cursor = 0
	case term.KeyEnd, "G":
		v.cursor = n - 1
	case term.KeyEnter, term.KeyRight, "l":
		e, ok := v.selected()
		if !ok {
			return
		}
		if e.IsDir {
			v.enter(e.Path)
			return
		}
		a.open(v.drive, e.Path)
	case term.KeyLeft, "h", term.KeyBackspace:
		if !v.up() {
			a.sideTarget = a.focus
			a.focus = 0
		}
	case "o":
		if e, ok := v.selected(); ok {
			a.open(v.drive, e.Path)
		}
	case "O":
		if e, ok := v.selected(); ok {
			if p, ok := a.absPath(v.drive, e.Path); ok {
				_ = opener.Reveal(p, filepath.Dir(p))
			} else {
				a.setStatus(a.offlineMsg(v.drive))
			}
		}
	case "r":
		a.startScan(v.drive)
	case "L":
		a.promptLabel(v.drive)
	}
	v.clamp()
}

func (a *app) open(d catalog.Drive, rel string) {
	p, ok := a.absPath(d, rel)
	if !ok {
		a.setStatus(a.offlineMsg(d))
		return
	}
	if _, err := os.Stat(p); err != nil {
		a.setStatus("File not found on the drive any more – press r to rescan")
		return
	}
	if err := opener.Open(p); err != nil {
		a.setStatus("Could not open: " + err.Error())
		return
	}
	a.setStatus("Opened " + path.Base(rel))
}

func (a *app) startInput(prompt, initial string, done func(string)) {
	a.mode = "input"
	a.inputPrompt = prompt
	a.input = initial
	a.inputDone = done
}

func (a *app) keyInput(k string) {
	switch k {
	case term.KeyEsc:
		a.mode = "browse"
	case term.KeyEnter:
		a.mode = "browse"
		if a.inputDone != nil {
			a.inputDone(a.input)
		}
	case term.KeyBackspace:
		r := []rune(a.input)
		if len(r) > 0 {
			a.input = string(r[:len(r)-1])
		}
	case term.KeyCtrlU:
		a.input = ""
	case term.KeyCtrlW:
		s := strings.TrimRight(a.input, " ")
		if i := strings.LastIndex(s, " "); i >= 0 {
			a.input = s[:i+1]
		} else {
			a.input = ""
		}
	default:
		if len([]rune(k)) == 1 {
			a.input += k
		}
	}
}

func (a *app) runSearch(s string) {
	s = strings.TrimSpace(s)
	a.resQuery = s
	if s == "" {
		return
	}
	q, err := query.Parse(s)
	if err != nil {
		a.setStatus("Search: " + err.Error())
		return
	}
	on := map[string]bool{}
	for id := range a.online {
		on[id] = true
	}
	hits, total, err := query.Run(a.store, q, on, 5000)
	if err != nil {
		a.setStatus("Search failed: " + err.Error())
		return
	}
	a.results, a.resTotal, a.resCur, a.resOff = hits, total, 0, 0
	a.mode = "results"
	if total == 0 {
		a.setStatus("Nothing found for “" + s + "”")
	} else {
		a.setStatus(fmt.Sprintf("%s results · Enter go to file · o open · Esc back", format.Int(total)))
	}
}

func (a *app) keyResults(k string) {
	switch k {
	case term.KeyEsc, "q", term.KeyLeft, "h":
		a.mode = "browse"
		return
	case "/":
		a.startInput("Search: ", a.resQuery, a.runSearch)
		return
	case term.KeyUp, "k":
		a.resCur--
	case term.KeyDown, "j":
		a.resCur++
	case term.KeyPgUp:
		a.resCur -= a.pageSize()
	case term.KeyPgDn:
		a.resCur += a.pageSize()
	case term.KeyHome, "g":
		a.resCur = 0
	case term.KeyEnd, "G":
		a.resCur = len(a.results) - 1
	case "o":
		if h, ok := a.hit(); ok {
			a.open(h.Drive, h.Entry.Path)
		}
	case term.KeyEnter, term.KeyRight, "l":
		if h, ok := a.hit(); ok {
			a.jumpTo(h.Drive, h.Entry)
		}
	}
	if a.resCur >= len(a.results) {
		a.resCur = len(a.results) - 1
	}
	if a.resCur < 0 {
		a.resCur = 0
	}
}

func (a *app) hit() (query.Hit, bool) {
	if a.resCur < 0 || a.resCur >= len(a.results) {
		return query.Hit{}, false
	}
	return a.results[a.resCur], true
}

func (a *app) jumpTo(d catalog.Drive, e catalog.Entry) {
	a.cur = a.view(d)
	a.cur.enter(e.Dir())
	for i, r := range a.cur.rows() {
		if r.Path == e.Path {
			a.cur.cursor = i
		}
	}
	a.focus = 1
	a.mode = "browse"
	for i, it := range a.items {
		if it.drive != nil && it.drive.ID == d.ID {
			a.side = i
		}
	}
}

func (a *app) promptLabel(d catalog.Drive) {
	a.startInput("New label for "+d.Label+": ", d.Label, func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || s == d.Label {
			return
		}
		_ = a.store.UpdateDrive(d.ID, func(dd *catalog.Drive) { dd.Label = s })
		if vol, ok := a.online[d.ID]; ok && d.HasMarker {
			if m, err := drives.ReadMarker(vol.MountPoint); err == nil && m.ID == d.ID {
				m.Label = s
				_ = drives.WriteMarker(vol.MountPoint, m)
			}
		}
		a.refreshDrives(false)
		a.setStatus("Renamed to " + s)
	})
}

func (a *app) promptLocation(d catalog.Drive) {
	a.startInput("Where is "+d.Label+" kept? ", d.Location, func(s string) {
		_ = a.store.UpdateDrive(d.ID, func(dd *catalog.Drive) { dd.Location = strings.TrimSpace(s) })
		a.refreshDrives(false)
		a.setStatus("Location saved")
	})
}

func (a *app) addVolume(v drives.Volume) {
	if v.MountPoint == "~" {
		a.startInput("Label for your home folder: ", "This computer", func(s string) {
			label := strings.TrimSpace(s)
			if label == "This computer" {
				label = ""
			}
			d, err := drives.AddFolder(a.store, "~", label)
			if err != nil {
				a.setStatus("Could not add your home folder: " + err.Error())
				return
			}
			a.refreshDrives(true)
			d, _ = a.store.Drive(d.ID)
			a.startScan(d)
		})
		return
	}
	a.startInput("Label for "+v.Display()+": ", v.Display(), func(s string) {
		d, warn, err := drives.Register(a.store, v, strings.TrimSpace(s), false)
		if err != nil {
			a.setStatus("Could not add drive: " + err.Error())
			return
		}
		a.refreshDrives(true)
		if warn != "" {
			a.setStatus("⚠ " + warn)
		}
		a.startScan(d)
	})
}

// ---------- scanning ----------

func (a *app) startScan(d catalog.Drive) {
	if a.scanning != "" {
		a.setStatus("A scan is already running: " + a.scanning)
		return
	}
	vol, ok := a.online[d.ID]
	if !ok {
		a.setStatus(a.offlineMsg(d))
		return
	}
	a.scanning = d.Label
	a.setStatus("Scanning " + d.Label + "…")
	ch := a.events
	go func() {
		last := time.Time{}
		res, err := scan.Drive(a.store, d, vol.MountPoint, d.ScanRoot, scan.Options{
			Progress: func(p scan.Progress) {
				if time.Since(last) < 200*time.Millisecond {
					return
				}
				last = time.Now()
				pp := p
				select {
				case ch <- scanEvent{driveID: d.ID, prog: &pp}:
				default:
				}
			},
		})
		ch <- scanEvent{driveID: d.ID, done: &res, err: err}
	}()
}

func (a *app) scanEvent(ev scanEvent) {
	switch {
	case ev.prog != nil:
		p := ev.prog
		if p.Phase == "thumbs" {
			a.setStatus(fmt.Sprintf("Scanning %s – previews %d/%d", a.scanning, p.Thumbs, p.Total))
		} else {
			a.setStatus(fmt.Sprintf("Scanning %s – %s files, %s", a.scanning, format.Int(int(p.Files)), format.Size(p.Bytes)))
		}
	case ev.done != nil:
		name := a.scanning
		a.scanning = ""
		if ev.err != nil {
			a.setStatus("Scan of " + name + " failed: " + ev.err.Error())
			return
		}
		r := ev.done
		msg := fmt.Sprintf("✔ %s scanned: %s files, %s folders, %s in %s", name, format.Int(r.Files),
			format.Int(r.Dirs), format.Size(r.Bytes), r.Duration.Round(time.Second))
		if r.Errors > 0 {
			msg += fmt.Sprintf(" (%d unreadable)", r.Errors)
		}
		a.setStatus(msg)
		a.refreshDrives(false)
		if v, ok := a.views[ev.driveID]; ok {
			if d, ok := a.store.Drive(ev.driveID); ok {
				v.drive = d
			}
			a.loadView(v)
		}
		a.copies = nil
		a.thumbs = map[string]image.Image{}
	}
}

// ---------- copies index ----------

func (a *app) copiesOf(driveID string, e catalog.Entry) []loc {
	key := e.Hash
	if key == "" {
		key = e.QuickHash
	}
	if key == "" || e.IsDir {
		return nil
	}
	if a.copies == nil {
		a.copies = map[string][]loc{}
		for _, d := range a.store.Drives() {
			es, _ := a.store.Entries(d.ID)
			for _, x := range es {
				if x.IsDir {
					continue
				}
				if x.Hash != "" {
					a.copies[x.Hash] = append(a.copies[x.Hash], loc{d.ID, x.Path})
				}
				if x.QuickHash != "" {
					a.copies[x.QuickHash] = append(a.copies[x.QuickHash], loc{d.ID, x.Path})
				}
			}
		}
	}
	var out []loc
	for _, l := range a.copies[key] {
		if l.drive == driveID && l.path == e.Path {
			continue
		}
		out = append(out, l)
	}
	return out
}

// ---------- thumbnails ----------

func (a *app) thumbFor(d catalog.Drive, e catalog.Entry) (image.Image, string) {
	var p, note string
	switch {
	case e.IsDir:
		p, note = a.store.FolderCoverPath(d.ID, e.Path), "folder cover"
	case e.Thumb:
		p = a.store.ThumbPath(d.ID, e.Path)
	default:
		tp := a.store.ThumbPath(d.ID, e.Path)
		if catalog.HasThumb(tp) {
			p = tp
		} else if media.Decodable(e.Ext()) {
			// Make one now if the drive is connected.
			if src, ok := a.absPath(d, e.Path); ok {
				if data, _, err := media.Thumbnail(src, e.Ext(), 256); err == nil {
					_ = os.MkdirAll(filepath.Dir(tp), 0o755)
					if os.WriteFile(tp, data, 0o644) == nil {
						p = tp
					}
				}
			}
		}
		if p == "" { // fall back to the folder's cover
			cp := a.store.FolderCoverPath(d.ID, e.Dir())
			if catalog.HasThumb(cp) && media.IsPhoto(e.Ext()) {
				p, note = cp, "folder cover (no preview saved for this file)"
			}
		}
	}
	if p == "" || !catalog.HasThumb(p) {
		return nil, ""
	}
	if im, ok := a.thumbs[p]; ok {
		return im, note
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	im, err := jpeg.Decode(f)
	if err != nil {
		return nil, ""
	}
	a.thumbs[p] = im
	return im, note
}

// halfBlocks renders an image into cols x rows terminal cells using the
// upper-half-block character with 24-bit colours (two pixels per cell).
func halfBlocks(im image.Image, cols, rows int) []string {
	b := im.Bounds()
	if cols < 1 || rows < 1 || b.Dx() == 0 || b.Dy() == 0 {
		return nil
	}
	pw, ph := cols, cols*b.Dy()/b.Dx()
	if ph > rows*2 {
		ph = rows * 2
		pw = ph * b.Dx() / b.Dy()
	}
	if pw < 1 {
		pw = 1
	}
	if ph < 2 {
		ph = 2
	}
	small := media.ResizeTo(im, pw, ph)
	var lines []string
	for y := 0; y+1 < ph; y += 2 {
		var sb strings.Builder
		for x := 0; x < pw; x++ {
			t := small.PixOffset(x, y)
			u := small.PixOffset(x, y+1)
			fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				small.Pix[t], small.Pix[t+1], small.Pix[t+2], small.Pix[u], small.Pix[u+1], small.Pix[u+2])
		}
		sb.WriteString(cReset)
		sb.WriteString(strings.Repeat(" ", cols-pw))
		lines = append(lines, sb.String())
	}
	return lines
}
