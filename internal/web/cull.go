package web

import (
	"github.com/kangarooo/drive-atlas-kartoteka/internal/opener"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/cull"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/lrcat"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/qr"
)

// handlePreview serves a large preview for culling: made from the file when
// the drive is connected, else the saved preview.
func (s *server) handlePreview(w http.ResponseWriter, r *http.Request) {
	d, ok := s.drive(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	rel := r.URL.Query().Get("p")
	size, _ := strconv.Atoi(r.URL.Query().Get("s"))
	if size < 256 || size > 2560 {
		size = 1600
	}
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(rel)), ".")
	if src, err := s.absPath(d, rel); err == nil && media.Decodable(ext) {
		if data, _, err := media.Thumbnail(src, ext, size); err == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "private, max-age=300")
			w.Write(data)
			return
		}
	}
	p := s.store.ThumbPath(d.ID, rel)
	if !catalog.HasThumb(p) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, p)
}

// handleRate sets a rating and/or label (and writes the sidecar when the
// drive is connected).
func (s *server) handleRate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		D       string  `json:"d"`
		P       string  `json:"p"`
		Rating  *int    `json:"rating"`
		Label   *string `json:"label"`
		Session string  `json:"session"`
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
	root := ""
	if roots, err := ops.ConnectedRoots(s.store); err == nil {
		root = roots[d.ID] // "" while the drive is unplugged: the sidecar is written later
	}
	if req.Session == "" {
		req.Session = cull.NewSession()
	}
	res, err := cull.Set(s.store, d.ID, req.P, root, req.Session, cull.Change{Rating: req.Rating, Label: req.Label})
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	s.invalidate(d.ID)
	writeJSON(w, res)
}

func (s *server) handleCullUndo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
	}
	if err := readJSON(r, &req); err != nil || req.Session == "" {
		fail(w, 400, "bad request")
		return
	}
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	res, err := cull.Undo(s.store, req.Session, roots)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.mu.Lock()
	s.views = map[string]*view{}
	s.mu.Unlock()
	writeJSON(w, res)
}

// syncPending writes sidecars of photos rated while their drive was
// unplugged, once it is connected (called when drives appear).
func (s *server) syncPending() {
	roots, err := ops.ConnectedRoots(s.store)
	if err == nil {
		_, _ = cull.Sync(s.store, roots)
	}
}

func (s *server) handleLightroom(w http.ResponseWriter, r *http.Request) {
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	ks, err := lrcat.Refresh(s.store, roots)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	type kj struct {
		Label, Path, Error string
		Folders, Unmapped  int
	}
	out := []kj{}
	for _, k := range ks {
		out = append(out, kj{k.Label, k.Path, k.Error, len(k.Folders), len(k.Unmapped)})
	}
	writeJSON(w, map[string]any{"catalogs": out})
}

// handleLabels returns a printable page of drive labels with QR codes.
func (s *server) handleLabels(w http.ResponseWriter, r *http.Request) {
	var ds []catalog.Drive
	if id := r.URL.Query().Get("d"); id != "" {
		d, ok := s.store.Drive(id)
		if !ok {
			fail(w, 404, "unknown drive")
			return
		}
		ds = append(ds, d)
	} else {
		for _, d := range s.store.Drives() {
			if d.Folder == "" {
				ds = append(ds, d)
			}
		}
	}
	page, err := qr.LabelsHTML(ds)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	if r.URL.Query().Get("open") == "1" {
		// From the app window: open the labels in the browser to print them.
		f, err := os.CreateTemp("", "drive-atlas-labels-*.html")
		if err == nil {
			_, _ = f.WriteString(page)
			f.Close()
			err = opener.Open(f.Name())
		}
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(page))
}
