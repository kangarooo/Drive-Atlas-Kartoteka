// Package web is the graphical interface of Drive Atlas. It runs a small
// web server on this computer only (127.0.0.1) and opens it in the browser,
// so the same program gives a window-style app on Windows, macOS and Linux
// without any extra software.
package web

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/diskcheck"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/dupes"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/opener"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/plugins"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/scan"
)

//go:embed static/index.html
var static embed.FS

// Options control the GUI server.
type Options struct {
	Addr        string // listen address, default 127.0.0.1:0 (random free port)
	OpenBrowser bool   // open the default browser once the server is up
	// AutoQuit stops the server once no browser tab has been open for a
	// while (used when the app is started by double-clicking).
	AutoQuit bool
	Version  string
	Logf     func(format string, args ...any)
	// Embedded: the pages are shown in Drive Atlas's own window (Wails),
	// which hands requests straight to the handler – no network port, no
	// browser. Links to web sites open in the default browser.
	Embedded bool
}

// Handler returns the window app's pages and API as an http.Handler, for
// showing them in an app window instead of a browser (see Options.Embedded).
func Handler(store *catalog.Store, opt Options) http.Handler {
	opt.Embedded = true
	var tok [16]byte
	_, _ = rand.Read(tok[:])
	s := &server{store: store, token: hex.EncodeToString(tok[:]), opt: opt, views: map[string]*view{}, lastPing: time.Now()}
	return s.routes()
}

type server struct {
	store *catalog.Store
	token string
	opt   Options
	host  string // expected Host header, e.g. 127.0.0.1:53211

	mu         sync.Mutex
	online     map[string]drives.Volume
	unknown    []drives.Volume
	polled     time.Time
	views      map[string]*view
	copies     map[string][]loc
	scanning   *scanState
	lastPing   time.Time
	seenWindow bool
	prevOnline map[string]bool             // for noticing drives being plugged in
	queue      []string                    // drives waiting for an automatic sync
	health     map[string]diskcheck.Report // latest check of each drive
	checking   map[string]bool
	connected  map[string]time.Time // when each drive was plugged in
	speed      map[string]*speedRun
}

type view struct {
	children map[string][]catalog.Entry
	agg      map[string]agg
}

type agg struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type loc struct{ drive, path string }

type scanState struct {
	DriveID string `json:"driveId"`
	Label   string `json:"label"`
	Phase   string `json:"phase"`
	Files   int64  `json:"files"`
	Bytes   int64  `json:"bytes"`
	Thumbs  int64  `json:"thumbs"`
	Total   int64  `json:"total"`
	Done    bool   `json:"done"`
	Message string `json:"message"`
	Error   string `json:"error,omitempty"`
	Auto    bool   `json:"auto"` // started because the drive was plugged in
}

// instanceFile records a running GUI so a second start reuses it.
type instanceFile struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

func (s *server) logf(f string, a ...any) {
	if s.opt.Logf != nil {
		s.opt.Logf(f, a...)
	}
}

// Run starts the GUI and blocks until it is stopped.
func Run(store *catalog.Store, opt Options) error {
	if opt.Addr == "" {
		opt.Addr = "127.0.0.1:0"
	}
	instPath := filepath.Join(store.Home, "gui.json")
	// Already running? Open the existing window instead of a second server.
	if url, ok := existingInstance(instPath); ok {
		logf := opt.Logf
		if logf == nil {
			logf = func(string, ...any) {}
		}
		logf("Drive Atlas is already running.\n")
		if opt.OpenBrowser {
			if err := opener.OpenAppWindow(url); err != nil {
				logf("Could not open a browser (%v).\nOpen this address in your browser:\n\n    %s\n\n", err, url)
				notify("Drive Atlas is running", "Open "+url+" in your browser")
				return nil
			}
		}
		logf("Opened it in your browser: %s\n", url)
		return nil
	}

	ln, err := net.Listen("tcp", opt.Addr)
	if err != nil {
		return err
	}
	var tok [16]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return err
	}
	s := &server{
		store:    store,
		token:    hex.EncodeToString(tok[:]),
		opt:      opt,
		host:     ln.Addr().String(),
		views:    map[string]*view{},
		lastPing: time.Now(),
	}
	url := "http://" + s.host + "/?t=" + s.token
	if b, err := json.Marshal(instanceFile{URL: url, Token: s.token, PID: os.Getpid()}); err == nil {
		_ = os.WriteFile(instPath, b, 0o600)
	}
	defer os.Remove(instPath)

	srv := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	s.logf("Drive Atlas is running at:\n\n    %s\n\n", url)
	if opt.OpenBrowser {
		go func() {
			time.Sleep(150 * time.Millisecond)
			s.logf("Opening it in your browser…\n")
			if err := opener.OpenAppWindow(url); err != nil {
				s.logf("Could not open a browser automatically (%v).\nCopy the address above into your browser.\n", err)
				notify("Drive Atlas is running", "Open "+url+" in your browser")
			}
		}()
	}
	if opt.AutoQuit {
		s.logf("It stops by itself about a minute after you close its browser tab (or press Ctrl+C).\n")
	} else {
		s.logf("Press Ctrl+C to stop.\n")
	}
	if opt.AutoQuit {
		go func() {
			for {
				time.Sleep(10 * time.Second)
				s.mu.Lock()
				idle := time.Since(s.lastPing)
				busy := s.scanning != nil && !s.scanning.Done
				seen := s.seenWindow
				s.mu.Unlock()
				// Before any window has connected, wait longer: the person may
				// be copying the address into a browser by hand.
				limit := 45 * time.Second
				if !seen {
					limit = 10 * time.Minute
				}
				if idle > limit && !busy {
					s.logf("No window open any more – stopping.\n")
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					_ = srv.Shutdown(ctx)
					cancel()
					return
				}
			}
		}()
	}
	// Ctrl+C or a log-out: stop cleanly so the instance file is removed.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}()
	err = srv.Serve(ln)
	signal.Stop(sig)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func existingInstance(p string) (string, bool) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false
	}
	var inst instanceFile
	if json.Unmarshal(b, &inst) != nil || inst.URL == "" {
		return "", false
	}
	base := strings.SplitN(inst.URL, "/?", 2)[0]
	req, err := http.NewRequest("GET", base+"/api/ping", nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("X-Drive-Atlas-Token", inst.Token)
	cl := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := cl.Do(req)
	if err != nil {
		return "", false
	}
	resp.Body.Close()
	return inst.URL, resp.StatusCode == 200
}

// ---------- routing & security ----------

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	api := map[string]http.HandlerFunc{
		"GET /api/ping":                       s.handlePing,
		"GET /api/drives":                     s.handleDrives,
		"GET /api/ls":                         s.handleLs,
		"GET /api/search":                     s.handleSearch,
		"GET /api/thumb":                      s.handleThumb,
		"GET /api/text":                       s.handleText,
		"GET /api/copies":                     s.handleCopies,
		"GET /api/dupes":                      s.handleDupes,
		"POST /api/open":                      s.handleOpen,
		"POST /api/scan":                      s.handleScan,
		"POST /api/add":                       s.handleAdd,
		"POST /api/drive":                     s.handleDriveEdit,
		"GET /api/drive/health":               s.handleDriveHealth,
		"POST /api/drive/health/check":        s.handleDriveCheck,
		"POST /api/drive/speedtest":           s.handleSpeedTest,
		"POST /api/refresh":                   s.handleRefresh,
		"GET /api/favorites":                  s.handleFavorites,
		"POST /api/favorite":                  s.handleFavorite,
		"GET /api/versions":                   s.handleVersions,
		"GET /api/folders":                    s.handleFolders,
		"GET /api/flatten":                    s.handleFlatten,
		"GET /api/similar":                    s.handleSimilar,
		"GET /api/pairs":                      s.handlePairs,
		"GET /api/diff":                       s.handleDiff,
		"GET /api/plans":                      s.handlePlans,
		"POST /api/plan/new":                  s.handlePlanNew,
		"POST /api/plan/apply":                s.handlePlanApply,
		"POST /api/plan/undo":                 s.handlePlanUndo,
		"POST /api/plan/rm":                   s.handlePlanRm,
		"GET /api/messy":                      s.handleMessy,
		"POST /api/organize":                  s.handleOrganize,
		"GET /api/presets":                    s.handlePresets,
		"POST /api/export":                    s.handleExport,
		"POST /api/publish/wp":                s.handlePublishWP,
		"POST /api/publish/rclone":            s.handlePublishRclone,
		"GET /api/protect/status":             s.handleProtectStatus,
		"GET /api/protect/health":             s.handleProtectHealth,
		"POST /api/protect/offload":           s.handleOffload,
		"GET /api/protect/reinstall":          s.handleReinstallCheck,
		"GET /api/protect/reinstall/apps":     s.handleReinstallApps,
		"POST /api/protect/reinstall/backup":  s.handleReinstallBackup,
		"POST /api/protect/reinstall/restore": s.handleReinstallRestore,
		"POST /api/backup/inspect":            s.handleBackupInspect,
		"POST /api/image":                     s.handleImage,
		"GET /api/understand":                 s.handleUnderstandInfo,
		"POST /api/understand":                s.handleUnderstand,
		"POST /api/desktop-index":             s.handleDesktopIndex,
		"GET /api/preview":                    s.handlePreview,
		"POST /api/rate":                      s.handleRate,
		"POST /api/cull/undo":                 s.handleCullUndo,
		"GET /api/lightroom":                  s.handleLightroom,
		"GET /api/labels":                     s.handleLabels,
		"POST /api/openurl":                   s.handleOpenURL,
	}
	for pattern, h := range api {
		mux.Handle(pattern, s.guard(h))
	}
	return mux
}

// guard allows only requests to our own address carrying the session token,
// so other web pages and other users of the computer can't use the API.
func (s *server) guard(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.opt.Embedded {
			// Requests come only from our own window, handed over in-process.
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
			return
		}
		if r.Host != s.host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		tok := r.Header.Get("X-Drive-Atlas-Token")
		if tok == "" {
			if c, err := r.Cookie("drive-atlas"); err == nil && r.Method == http.MethodGet {
				tok = c.Value // <img> requests carry the cookie only
			}
		}
		if tok != s.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	})
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if s.opt.Embedded {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		s.writePage(w)
		return
	}
	if r.Host != s.host {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if t := r.URL.Query().Get("t"); t != "" {
		if t != s.token {
			http.Error(w, "this link has expired – start Drive Atlas again", http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "drive-atlas", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	c, err := r.Cookie("drive-atlas")
	if err != nil || c.Value != s.token {
		http.Error(w, "open Drive Atlas from its app icon or `drive-atlas gui`", http.StatusForbidden)
		return
	}
	s.writePage(w)
}

func (s *server) writePage(w http.ResponseWriter) {
	b, _ := static.ReadFile("static/index.html")
	page := strings.Replace(string(b), "{{TOKEN}}", s.token, 1)
	page = strings.Replace(page, "{{VERSION}}", s.opt.Version, 1)
	page = strings.Replace(page, "{{EMBEDDED}}", strconv.FormatBool(s.opt.Embedded), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'")
	_, _ = w.Write([]byte(page))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}

// ---------- drive state ----------

func (s *server) refresh(force bool) {
	s.mu.Lock()
	if !force && time.Since(s.polled) < 2*time.Second {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	online, matches, err := drives.Connected(s.store)
	if err != nil {
		online = map[string]drives.Volume{}
	}
	drives.TouchConnected(s.store, matches)
	var unknown []drives.Volume
	for _, m := range matches {
		if m.Drive == nil {
			unknown = append(unknown, m.Volume)
		}
	}
	s.mu.Lock()
	s.online, s.unknown, s.polled = online, unknown, time.Now()
	first := s.prevOnline == nil
	now := map[string]bool{}
	for id := range online {
		now[id] = true
		if s.prevOnline[id] || first {
			continue
		}
		if !first {
			s.startCheckLocked(id, online[id], true)
		}
		s.enqueueLocked(id) // plugged in again: bring its catalog up to date
		go s.syncPending()  // and write ratings made while it was away
		if d, ok := s.store.Drive(id); ok {
			go plugins.Fire(s.store.Home, s.opt.Version, "drive-connected", map[string]any{"drive": d.ID, "label": d.Label, "mount": online[id].MountPoint})
		}
	}
	if s.connected == nil {
		s.connected = map[string]time.Time{}
	}
	for id := range now {
		if _, ok := s.connected[id]; !ok {
			s.connected[id] = time.Now()
		}
	}
	for id := range s.prevOnline {
		if !now[id] {
			since := s.connected[id]
			delete(s.connected, id)
			go diskcheck.OnDisconnect(s.store, id, since)
		}
	}
	if first {
		// Check drives that were already connected when the app started,
		// unless they were checked in the last day.
		for id, v := range online {
			if r, ok := s.latestHealthLocked(id); !ok || time.Since(r.Time) > 24*time.Hour {
				s.startCheckLocked(id, v, false)
			}
		}
	}
	s.prevOnline = now
	s.mu.Unlock()
	if first {
		// At start, sync connected drives whose catalog is more than 6 hours old.
		for _, d := range s.store.Drives() {
			if online[d.ID].MountPoint != "" && time.Since(d.LastScan) > 6*time.Hour && !d.LastScan.IsZero() {
				s.mu.Lock()
				s.enqueueLocked(d.ID)
				s.mu.Unlock()
			}
		}
	}
	s.startQueued()
}

// enqueueLocked queues an automatic sync of a drive, unless it is switched
// off for that drive or the drive is the whole system disk.
func (s *server) enqueueLocked(id string) {
	d, ok := s.store.Drive(id)
	if !ok || d.NoAutoSync || d.LastScan.IsZero() || d.Role == "system" || d.Folder != "" {
		return
	}
	for _, q := range s.queue {
		if q == id {
			return
		}
	}
	s.queue = append(s.queue, id)
}

// startQueued starts the next queued sync if no scan is running.
func (s *server) startQueued() {
	s.mu.Lock()
	if len(s.queue) == 0 || (s.scanning != nil && !s.scanning.Done) {
		s.mu.Unlock()
		return
	}
	id := s.queue[0]
	s.queue = s.queue[1:]
	vol, ok := s.online[id]
	s.mu.Unlock()
	d, found := s.store.Drive(id)
	if !ok || !found {
		s.startQueued()
		return
	}
	if err := s.startScan(d, vol, ""); err == nil {
		s.mu.Lock()
		if s.scanning != nil {
			s.scanning.Auto = true
		}
		s.mu.Unlock()
	}
}

func (s *server) mount(id string) (drives.Volume, bool) {
	s.refresh(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.online[id]
	return v, ok
}

// absPath maps a catalog path to the real file on a connected drive,
// refusing anything that would step outside the drive.
func (s *server) absPath(d catalog.Drive, rel string) (string, error) {
	vol, ok := s.mount(d.ID)
	if !ok {
		msg := d.Label + " is not connected"
		if d.Location != "" {
			msg += " (kept at: " + d.Location + ")"
		}
		return "", errors.New(msg)
	}
	clean := path.Clean("/" + strings.TrimPrefix(rel, "/"))
	if strings.Contains(clean, "..") {
		return "", errors.New("bad path")
	}
	root := filepath.Join(vol.MountPoint, filepath.FromSlash(d.ScanRoot))
	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(clean, "/"))), nil
}

func (s *server) drive(r *http.Request) (catalog.Drive, bool) {
	id := r.URL.Query().Get("d")
	return s.store.Drive(id)
}

func (s *server) viewOf(id string) *view {
	s.mu.Lock()
	if v, ok := s.views[id]; ok {
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()
	es, _ := s.store.Entries(id)
	v := &view{children: map[string][]catalog.Entry{}, agg: map[string]agg{}}
	seen := map[string]bool{}
	for _, e := range es {
		if e.IsDir {
			seen[e.Path] = true
		}
	}
	for _, e := range es {
		parent := e.Dir()
		v.children[parent] = append(v.children[parent], e)
		for p := parent; p != "" && !seen[p]; p = dirOf(p) {
			seen[p] = true
			v.children[dirOf(p)] = append(v.children[dirOf(p)], catalog.Entry{Path: p, IsDir: true})
		}
		if !e.IsDir {
			for p := parent; ; p = dirOf(p) {
				g := v.agg[p]
				g.Files++
				g.Bytes += e.Size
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
	s.mu.Lock()
	s.views[id] = v
	s.mu.Unlock()
	return v
}

func (s *server) invalidate(id string) {
	s.mu.Lock()
	delete(s.views, id)
	s.copies = nil
	s.mu.Unlock()
}

func dirOf(p string) string {
	d := path.Dir(p)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// ---------- handlers ----------

func (s *server) handlePing(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.lastPing = time.Now()
	s.seenWindow = true
	s.mu.Unlock()
	writeJSON(w, map[string]string{"ok": "yes", "version": s.opt.Version})
}

type driveJSON struct {
	ID         string      `json:"id"`
	Label      string      `json:"label"`
	Location   string      `json:"location"`
	Notes      string      `json:"notes"`
	Role       string      `json:"role"`
	Online     bool        `json:"online"`
	Mount      string      `json:"mount"`
	FileCount  int         `json:"fileCount"`
	TotalBytes uint64      `json:"totalBytes"`
	Capacity   uint64      `json:"capacity"`
	Free       uint64      `json:"free"`
	FSType     string      `json:"fsType"`
	LastSeen   time.Time   `json:"lastSeen"`
	LastScan   time.Time   `json:"lastScan"`
	HasMarker  bool        `json:"hasMarker"`
	ScanRoot   string      `json:"scanRoot"`
	Folder     string      `json:"folder,omitempty"` // a folder on this computer, not a drive
	HasCover   bool        `json:"hasCover"`
	ThumbMode  string      `json:"thumbMode"`
	AutoSync   bool        `json:"autoSync"`
	Favorites  int         `json:"favorites"`
	Health     *healthJSON `json:"health,omitempty"`
}

type healthJSON struct {
	Level    string    `json:"level"`
	Summary  string    `json:"summary"`
	Time     time.Time `json:"time"`
	Checking bool      `json:"checking,omitempty"`
}

type volumeJSON struct {
	Mount     string `json:"mount"`
	Label     string `json:"label"`
	Capacity  uint64 `json:"capacity"`
	Free      uint64 `json:"free"`
	FSType    string `json:"fsType"`
	System    bool   `json:"system"`
	Removable bool   `json:"removable"`
	Home      bool   `json:"home"` // "this computer – home folder" rather than a drive
}

func (s *server) handleDrives(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.lastPing = time.Now()
	s.seenWindow = true
	s.mu.Unlock()
	s.refresh(false)
	s.mu.Lock()
	online := s.online
	unknown := s.unknown
	var sc *scanState
	if s.scanning != nil {
		cp := *s.scanning
		sc = &cp
	}
	queued := len(s.queue)
	s.mu.Unlock()
	out := struct {
		Drives   []driveJSON  `json:"drives"`
		Volumes  []volumeJSON `json:"volumes"`
		Scanning *scanState   `json:"scanning"`
		Queued   int          `json:"queued"`
		Version  string       `json:"version"`
		Catalog  string       `json:"catalog"`
	}{Drives: []driveJSON{}, Volumes: []volumeJSON{}, Scanning: sc, Queued: queued, Version: s.opt.Version, Catalog: s.store.Home}
	favCount := map[string]int{}
	for _, f := range s.store.Favorites() {
		favCount[f.DriveID]++
	}
	for _, d := range s.store.Drives() {
		v, on := online[d.ID]
		out.Drives = append(out.Drives, driveJSON{
			ID: d.ID, Label: d.Label, Location: d.Location, Notes: d.Notes, Role: d.Role, Online: on,
			Mount: v.MountPoint, FileCount: d.FileCount, TotalBytes: d.TotalBytes, Capacity: d.Capacity,
			Free: v.Free, FSType: d.FSType, LastSeen: d.LastSeen, LastScan: d.LastScan, HasMarker: d.HasMarker,
			ScanRoot: d.ScanRoot, Folder: d.Folder, HasCover: catalog.HasThumb(s.store.FolderCoverPath(d.ID, "")),
			ThumbMode: d.ThumbMode, AutoSync: !d.NoAutoSync, Favorites: favCount[d.ID],
		})
		s.mu.Lock()
		if r, ok := s.latestHealthLocked(d.ID); ok || s.checking[d.ID] {
			out.Drives[len(out.Drives)-1].Health = &healthJSON{Level: r.Level, Summary: r.Summary, Time: r.Time, Checking: s.checking[d.ID]}
		}
		s.mu.Unlock()
		if !on {
			out.Drives[len(out.Drives)-1].Free = d.FreeBytes
		}
	}
	sort.SliceStable(out.Drives, func(i, j int) bool { return out.Drives[i].Online && !out.Drives[j].Online })
	if home, err := drives.HomeDir(); err == nil && !drives.HomeCatalogued(s.store) {
		hv := drives.FolderVolume(home)
		out.Volumes = append(out.Volumes, volumeJSON{Mount: "~", Label: "This computer – home folder",
			Capacity: hv.Capacity, Free: hv.Free, FSType: home, Home: true})
	}
	for _, v := range unknown {
		if drives.OwnDisk(v) {
			continue // the computer's own disk is catalogued folder by folder only
		}
		out.Volumes = append(out.Volumes, volumeJSON{Mount: v.MountPoint, Label: v.Display(), Capacity: v.Capacity,
			Free: v.Free, FSType: v.FSType, System: v.System, Removable: v.Removable})
	}
	writeJSON(w, out)
}

type entryJSON struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
	Created int64  `json:"created,omitempty"`
	Ext     string `json:"ext,omitempty"`
	Taken   int64  `json:"taken,omitempty"`
	Camera  string `json:"camera,omitempty"`
	Tags    string `json:"tags,omitempty"`
	Rating  int    `json:"rating,omitempty"`
	Label   string `json:"label,omitempty"`
	Kind    string `json:"kind"`
	Files   int    `json:"files,omitempty"`
	Thumb   bool   `json:"thumb"` // a preview can be shown (saved, or can be made now)
	Fav     bool   `json:"fav,omitempty"`
}

func (s *server) entryJSON(d catalog.Drive, v *view, e catalog.Entry, online bool) entryJSON {
	j := entryJSON{Name: e.Name(), Path: e.Path, Dir: e.IsDir, Size: e.Size, MTime: e.ModTime, Created: e.Created, Ext: e.Ext(),
		Taken: e.Taken, Camera: e.Camera, Tags: strings.TrimSpace(strings.ReplaceAll(e.Tags, "~ai", "")), Rating: e.Rating, Label: e.Label, Kind: string(media.KindOf(e.Ext()))}
	if e.IsDir {
		j.Kind = "folder"
		if v != nil {
			g := v.agg[e.Path]
			j.Files, j.Size = g.Files, g.Bytes
		}
		j.Thumb = catalog.HasThumb(s.store.FolderCoverPath(d.ID, e.Path))
	} else {
		j.Thumb = e.Thumb || catalog.HasThumb(s.store.ThumbPath(d.ID, e.Path)) || (online && media.Decodable(e.Ext()))
	}
	return j
}

func (s *server) handleLs(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drive(r)
	if !ok {
		fail(w, 404, "unknown drive")
		return
	}
	dir := strings.Trim(r.URL.Query().Get("dir"), "/")
	_, online := s.mount(d.ID)
	v := s.viewOf(d.ID)
	kids := v.children[dir]
	out := struct {
		Drive   string      `json:"drive"`
		Dir     string      `json:"dir"`
		Online  bool        `json:"online"`
		Summary agg         `json:"summary"`
		Entries []entryJSON `json:"entries"`
	}{Drive: d.ID, Dir: dir, Online: online, Summary: v.agg[dir], Entries: make([]entryJSON, 0, len(kids))}
	favs := s.favSet()
	for _, e := range kids {
		j := s.entryJSON(d, v, e, online)
		j.Fav = favs[d.ID+"|"+e.Path]
		out.Entries = append(out.Entries, j)
	}
	writeJSON(w, out)
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query().Get("q")
	q, err := query.Parse(qs)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if q.Empty() {
		writeJSON(w, map[string]any{"total": 0, "hits": []any{}})
		return
	}
	s.refresh(false)
	s.mu.Lock()
	on := map[string]bool{}
	for id := range s.online {
		on[id] = true
	}
	s.mu.Unlock()
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	hits, total, err := query.Run(s.store, q, on, limit)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	type hitJSON struct {
		DriveID string `json:"driveId"`
		Label   string `json:"label"`
		Online  bool   `json:"online"`
		entryJSON
	}
	out := make([]hitJSON, 0, len(hits))
	favs := s.favSet()
	for _, h := range hits {
		var v *view
		if h.Entry.IsDir {
			v = s.viewOf(h.Drive.ID)
		}
		out = append(out, hitJSON{DriveID: h.Drive.ID, Label: h.Drive.Label, Online: h.Online,
			entryJSON: s.entryJSON(h.Drive, v, h.Entry, h.Online)})
		out[len(out)-1].Fav = favs[h.Drive.ID+"|"+h.Entry.Path]
	}
	writeJSON(w, map[string]any{"total": total, "hits": out})
}

func (s *server) handleThumb(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drive(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rel := r.URL.Query().Get("p")
	var p string
	if r.URL.Query().Get("dir") == "1" {
		p = s.store.FolderCoverPath(d.ID, strings.Trim(rel, "/"))
	} else {
		p = s.store.ThumbPath(d.ID, rel)
		if !catalog.HasThumb(p) {
			ext := strings.TrimPrefix(strings.ToLower(path.Ext(rel)), ".")
			src, err := s.absPath(d, rel)
			if err != nil || !media.Decodable(ext) {
				http.NotFound(w, r)
				return
			}
			size := 320
			data, _, err := media.Thumbnail(src, ext, size)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, data, 0o644)
		}
	}
	if !catalog.HasThumb(p) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=600")
	http.ServeFile(w, r, p)
}

var textExts = map[string]bool{"txt": true, "md": true, "csv": true, "json": true, "xml": true, "yml": true,
	"yaml": true, "toml": true, "ini": true, "log": true, "go": true, "py": true, "js": true, "ts": true,
	"php": true, "html": true, "htm": true, "css": true, "sh": true, "srt": true, "xmp": true, "conf": true}

func (s *server) handleText(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drive(r)
	if !ok {
		fail(w, 404, "unknown drive")
		return
	}
	rel := r.URL.Query().Get("p")
	if !textExts[strings.TrimPrefix(strings.ToLower(path.Ext(rel)), ".")] {
		fail(w, 400, "not a text file")
		return
	}
	src, err := s.absPath(d, rel)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	f, err := os.Open(src)
	if err != nil {
		fail(w, 404, err.Error())
		return
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	writeJSON(w, map[string]string{"text": strings.ToValidUTF8(string(buf[:n]), "?")})
}

func (s *server) handleCopies(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drive(r)
	if !ok {
		fail(w, 404, "unknown drive")
		return
	}
	rel := r.URL.Query().Get("p")
	es, _ := s.store.Entries(d.ID)
	var key string
	for _, e := range es {
		if e.Path == rel && !e.IsDir {
			key = e.Hash
			if key == "" {
				key = e.QuickHash
			}
		}
	}
	type copyJSON struct {
		DriveID string `json:"driveId"`
		Label   string `json:"label"`
		Online  bool   `json:"online"`
		Path    string `json:"path"`
	}
	out := []copyJSON{}
	if key == "" {
		writeJSON(w, map[string]any{"known": false, "copies": out})
		return
	}
	s.mu.Lock()
	idx := s.copies
	s.mu.Unlock()
	if idx == nil {
		idx = map[string][]loc{}
		for _, dd := range s.store.Drives() {
			ees, _ := s.store.Entries(dd.ID)
			for _, e := range ees {
				if e.IsDir {
					continue
				}
				if e.Hash != "" {
					idx[e.Hash] = append(idx[e.Hash], loc{dd.ID, e.Path})
				}
				if e.QuickHash != "" {
					idx[e.QuickHash] = append(idx[e.QuickHash], loc{dd.ID, e.Path})
				}
			}
		}
		s.mu.Lock()
		s.copies = idx
		s.mu.Unlock()
	}
	s.mu.Lock()
	online := s.online
	s.mu.Unlock()
	for _, l := range idx[key] {
		if l.drive == d.ID && l.path == rel {
			continue
		}
		label := l.drive
		if dd, ok := s.store.Drive(l.drive); ok {
			label = dd.Label
		}
		_, on := online[l.drive]
		out = append(out, copyJSON{DriveID: l.drive, Label: label, Online: on, Path: l.path})
	}
	writeJSON(w, map[string]any{"known": true, "copies": out})
}

func (s *server) handleDupes(w http.ResponseWriter, r *http.Request) {
	min := int64(1 << 10)
	if v := r.URL.Query().Get("min"); v != "" {
		if n, err := query.ParseSize(v); err == nil {
			min = n
		}
	}
	s.refresh(true)
	s.mu.Lock()
	mounts := map[string]string{}
	for id, v := range s.online {
		mounts[id] = v.MountPoint
	}
	s.mu.Unlock()
	groups, err := dupes.Find(s.store, dupes.Options{MinSize: min, Online: mounts})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.mu.Lock()
	s.copies = nil
	s.mu.Unlock()
	labels := map[string]string{}
	for _, d := range s.store.Drives() {
		labels[d.ID] = d.Label
	}
	type memberJSON struct {
		DriveID string `json:"driveId"`
		Label   string `json:"label"`
		Path    string `json:"path"`
		Online  bool   `json:"online"`
	}
	type groupJSON struct {
		Name    string       `json:"name"`
		Size    int64        `json:"size"`
		Exact   bool         `json:"exact"`
		Wasted  int64        `json:"wasted"`
		Members []memberJSON `json:"members"`
	}
	out := []groupJSON{}
	var wasted int64
	for i, g := range groups {
		wasted += g.Wasted()
		if i >= 500 {
			continue
		}
		gj := groupJSON{Name: path.Base(g.Members[0].Path), Size: g.Size, Exact: g.Exact, Wasted: g.Wasted()}
		for _, m := range g.Members {
			gj.Members = append(gj.Members, memberJSON{DriveID: m.DriveID, Label: labels[m.DriveID], Path: m.Path, Online: m.Online})
		}
		out = append(out, gj)
	}
	writeJSON(w, map[string]any{"groups": out, "count": len(groups), "wasted": wasted})
}

func (s *server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		D      string `json:"d"`
		P      string `json:"p"`
		Reveal bool   `json:"reveal"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	d, ok := s.store.Drive(req.D)
	if !ok {
		fail(w, 404, "unknown drive")
		return
	}
	p, err := s.absPath(d, req.P)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	if _, err := os.Stat(p); err != nil {
		fail(w, 404, "not found on the drive any more – rescan it")
		return
	}
	if req.Reveal {
		err = opener.Reveal(p, filepath.Dir(p))
	} else {
		err = opener.Open(p)
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *server) startScan(d catalog.Drive, vol drives.Volume, thumbs scan.ThumbMode) error {
	s.mu.Lock()
	if s.scanning != nil && !s.scanning.Done {
		s.mu.Unlock()
		return errors.New("a scan is already running: " + s.scanning.Label)
	}
	st := &scanState{DriveID: d.ID, Label: d.Label, Phase: "walk"}
	s.scanning = st
	s.mu.Unlock()
	go func() {
		res, err := scan.Drive(s.store, d, vol.MountPoint, d.ScanRoot, scan.Options{
			Thumbs: thumbs,
			Progress: func(p scan.Progress) {
				s.mu.Lock()
				st.Phase, st.Files, st.Bytes, st.Thumbs, st.Total = p.Phase, p.Files, p.Bytes, p.Thumbs, p.Total
				s.mu.Unlock()
			},
		})
		s.invalidate(d.ID)
		s.mu.Lock()
		st.Done = true
		if err != nil {
			st.Error = err.Error()
			st.Message = "Scan of " + d.Label + " failed: " + err.Error()
		} else {
			st.Files, st.Bytes = int64(res.Files), res.Bytes
			st.Message = fmt.Sprintf("%s scanned: %d files, %d folders in %s", d.Label, res.Files, res.Dirs,
				res.Duration.Round(time.Second))
			if res.Errors > 0 {
				st.Message += fmt.Sprintf(" (%d could not be read)", res.Errors)
			}
			if st.Auto {
				st.Message = "Synced " + st.Message
			}
		}
		s.mu.Unlock()
		if err == nil {
			plugins.Fire(s.store.Home, s.opt.Version, "scan-done", map[string]any{"drive": d.ID, "label": d.Label,
				"files": res.Files, "folders": res.Dirs, "bytes": res.Bytes})
		}
		s.startQueued()
	}()
	return nil
}

func (s *server) handleScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		D      string `json:"d"`
		Thumbs string `json:"thumbs"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	d, ok := s.store.Drive(req.D)
	if !ok {
		fail(w, 404, "unknown drive")
		return
	}
	s.refresh(true)
	vol, ok := s.mount(d.ID)
	if !ok {
		fail(w, 409, d.Label+" is not connected")
		return
	}
	if err := s.startScan(d, vol, thumbMode(req.Thumbs)); err != nil {
		fail(w, 409, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func thumbMode(s string) scan.ThumbMode {
	switch s {
	case "all":
		return scan.ThumbsAll
	case "large":
		return scan.ThumbsLarge
	case "none":
		return scan.ThumbsNone
	case "cover":
		return scan.ThumbsCover
	}
	return "" // keep the drive's own setting
}

func (s *server) handleAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount    string `json:"mount"`
		Label    string `json:"label"`
		Location string `json:"location"`
		NoMarker bool   `json:"noMarker"`
		Thumbs   string `json:"thumbs"`
		Folder   string `json:"folder"` // a folder on this computer: "~", "~/Pictures", or an absolute path
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	s.refresh(true)
	if req.Folder != "" || req.Mount == "~" {
		f := req.Folder
		if f == "" {
			f = "~"
		}
		s.addFolder(w, f, req.Label, req.Location, thumbMode(req.Thumbs))
		return
	}
	s.mu.Lock()
	var vol *drives.Volume
	for i := range s.unknown {
		if s.unknown[i].MountPoint == req.Mount {
			v := s.unknown[i]
			vol = &v
		}
	}
	s.mu.Unlock()
	if vol == nil {
		fail(w, 404, "that drive is no longer connected")
		return
	}
	d, warn, err := drives.Register(s.store, *vol, strings.TrimSpace(req.Label), req.NoMarker)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if loc := strings.TrimSpace(req.Location); loc != "" {
		_ = s.store.UpdateDrive(d.ID, func(dd *catalog.Drive) { dd.Location = loc })
	}
	s.refresh(true)
	d, _ = s.store.Drive(d.ID)
	tm := thumbMode(req.Thumbs)
	if tm == "" {
		tm = scan.ThumbsCover
	}
	if err := s.startScan(d, *vol, tm); err != nil {
		warn = strings.TrimSpace(warn + " " + err.Error())
	}
	writeJSON(w, map[string]string{"id": d.ID, "warning": warn})
}

func (s *server) handleDriveEdit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		D        string  `json:"d"`
		Label    *string `json:"label"`
		Location *string `json:"location"`
		Notes    *string `json:"notes"`
		Role     *string `json:"role"`
		AutoSync *bool   `json:"autoSync"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	d, ok := s.store.Drive(req.D)
	if !ok {
		fail(w, 404, "unknown drive")
		return
	}
	err := s.store.UpdateDrive(d.ID, func(dd *catalog.Drive) {
		if req.Label != nil && strings.TrimSpace(*req.Label) != "" {
			dd.Label = strings.TrimSpace(*req.Label)
		}
		if req.Location != nil {
			dd.Location = strings.TrimSpace(*req.Location)
		}
		if req.Notes != nil {
			dd.Notes = strings.TrimSpace(*req.Notes)
		}
		if req.Role != nil {
			dd.Role = strings.TrimSpace(*req.Role)
		}
		if req.AutoSync != nil {
			dd.NoAutoSync = !*req.AutoSync
		}
	})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	// Keep the marker on the drive in step with the new label.
	if req.Label != nil {
		if vol, ok := s.mount(d.ID); ok && d.HasMarker {
			if m, err := drives.ReadMarker(vol.MountPoint); err == nil && m.ID == d.ID {
				m.Label = strings.TrimSpace(*req.Label)
				_ = drives.WriteMarker(vol.MountPoint, m)
			}
		}
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	_ = s.store.Reload()
	s.refresh(true)
	writeJSON(w, map[string]bool{"ok": true})
}

// notify shows a desktop notification where the system offers a simple way
// (Linux notify-send, macOS osascript); used when no browser could be opened
// and there may be no terminal to print to.
func notify(title, body string) {
	switch runtime.GOOS {
	case "linux", "freebsd", "openbsd", "netbsd":
		if p, err := exec.LookPath("notify-send"); err == nil {
			_ = hidecmd.Command(p, title, body).Run()
		}
	case "darwin":
		_ = hidecmd.Command("osascript", "-e", "display notification "+strconv.Quote(body)+" with title "+strconv.Quote(title)).Run()
	}
}

func (s *server) favSet() map[string]bool {
	m := map[string]bool{}
	for _, f := range s.store.Favorites() {
		m[f.DriveID+"|"+f.Path] = true
	}
	return m
}

func (s *server) handleFavorites(w http.ResponseWriter, r *http.Request) {
	s.refresh(false)
	s.mu.Lock()
	online := s.online
	s.mu.Unlock()
	type favJSON struct {
		DriveID string `json:"driveId"`
		Label   string `json:"label"`
		Online  bool   `json:"online"`
		Note    string `json:"note"`
		Missing bool   `json:"missing"` // no longer in the catalog (moved or deleted)
		entryJSON
	}
	out := []favJSON{}
	for _, f := range s.store.Favorites() {
		d, ok := s.store.Drive(f.DriveID)
		if !ok {
			continue
		}
		_, on := online[d.ID]
		fj := favJSON{DriveID: d.ID, Label: d.Label, Online: on, Note: f.Note}
		var found *catalog.Entry
		es, _ := s.store.Entries(d.ID)
		for i := range es {
			if es[i].Path == f.Path {
				found = &es[i]
				break
			}
		}
		if found == nil {
			fj.Missing = true
			fj.entryJSON = entryJSON{Name: path.Base(f.Path), Path: f.Path, Kind: "other", Fav: true}
		} else {
			var v *view
			if found.IsDir {
				v = s.viewOf(d.ID)
			}
			fj.entryJSON = s.entryJSON(d, v, *found, on)
			fj.Fav = true
		}
		out = append(out, fj)
	}
	writeJSON(w, map[string]any{"favorites": out})
}

func (s *server) handleFavorite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		D    string `json:"d"`
		P    string `json:"p"`
		On   bool   `json:"on"`
		Note string `json:"note"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	if _, ok := s.store.Drive(req.D); !ok {
		fail(w, 404, "unknown drive")
		return
	}
	if err := s.store.SetFavorite(req.D, req.P, strings.TrimSpace(req.Note), req.On); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// addFolder catalogues the home folder, or a folder inside it, as its own
// entry. Nothing is written to the computer's own disk.
func (s *server) addFolder(w http.ResponseWriter, folder, label, location string, tm scan.ThumbMode) {
	label = strings.TrimSpace(label)
	if label == "This computer – home folder" || label == "This computer" {
		label = ""
	}
	d, err := drives.AddFolder(s.store, folder, label)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if loc := strings.TrimSpace(location); loc != "" {
		_ = s.store.UpdateDrive(d.ID, func(dd *catalog.Drive) { dd.Location = loc })
	}
	s.mu.Lock()
	s.views = map[string]*view{}
	s.mu.Unlock()
	s.refresh(true)
	d, _ = s.store.Drive(d.ID)
	if tm == "" {
		tm = scan.ThumbsCover
	}
	warn := ""
	if err := s.startScan(d, drives.FolderVolume(d.Folder), tm); err != nil {
		warn = err.Error()
	}
	writeJSON(w, map[string]string{"id": d.ID, "warning": warn})
}

// handleOpenURL opens a web address in the default browser (from the app
// window, where links can't open a browser tab themselves).
func (s *server) handleOpenURL(w http.ResponseWriter, r *http.Request) {
	var req struct{ URL string }
	if err := readJSON(r, &req); err != nil || !(strings.HasPrefix(req.URL, "https://") || strings.HasPrefix(req.URL, "http://")) {
		fail(w, 400, "only web addresses can be opened")
		return
	}
	if err := opener.OpenURL(req.URL); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
