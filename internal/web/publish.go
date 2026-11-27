package web

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/publish"
)

func (s *server) handlePresets(w http.ResponseWriter, r *http.Request) {
	_, rc := publish.RcloneAvailable()
	writeJSON(w, map[string]any{"presets": publish.Presets, "rclone": rc})
}

// handleExport makes publishable copies of the photos in a folder.
func (s *server) handleExport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Drive     string             `json:"drive"`
		Folder    string             `json:"folder"`
		Target    string             `json:"target"`
		Preset    string             `json:"preset"`
		Size      int                `json:"size"`
		Quality   int                `json:"quality"`
		Format    string             `json:"format"`
		Watermark *publish.Watermark `json:"watermark"`
		KeepGPS   bool               `json:"keepGps"`
		StripAll  bool               `json:"stripAll"`
		Recursive bool               `json:"recursive"`
		Only      string             `json:"only"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	p, ok := publish.FindPreset(req.Preset)
	if !ok {
		fail(w, 400, "unknown preset")
		return
	}
	if req.Size > 0 {
		p.Long = req.Size
	}
	if req.Quality > 0 {
		p.Quality = req.Quality
	}
	if strings.TrimSpace(req.Target) == "" {
		fail(w, 400, "choose a new folder for the copies")
		return
	}
	target, err := drives.ExpandPath(req.Target)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	root, ok := roots[req.Drive]
	if !ok {
		fail(w, 409, "that drive is not connected; exporting needs the original photos")
		return
	}
	if req.Watermark != nil && strings.TrimSpace(req.Watermark.File) == "" {
		req.Watermark = nil
	} else if req.Watermark != nil {
		if req.Watermark.File, err = drives.ExpandPath(req.Watermark.File); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	res, err := publish.Export(s.store, req.Drive, root, req.Folder, target, publish.Options{Preset: p, Format: req.Format,
		Watermark: req.Watermark, KeepGPS: req.KeepGPS, StripAll: req.StripAll, Recursive: req.Recursive, Filter: req.Only})
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	writeJSON(w, res)
}

func (s *server) handlePublishWP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir, Site, User, Password, Status, Title, Category string
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	dir, err := drives.ExpandPath(req.Dir)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	res, err := publish.FromDir(dir)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	wp := &publish.WordPress{Site: strings.TrimSpace(req.Site), User: strings.TrimSpace(req.User), Password: req.Password}
	name, err := wp.Check()
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	gs, err := wp.Upload(res, publish.UploadOptions{Status: req.Status, Title: req.Title, Category: req.Category})
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	writeJSON(w, map[string]any{"user": name, "galleries": gs})
}

func (s *server) handlePublishRclone(w http.ResponseWriter, r *http.Request) {
	var req struct{ Dir, Remote string }
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	dir, err := drives.ExpandPath(req.Dir)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var out bytes.Buffer
	if err := publish.Rclone(dir, strings.TrimSpace(req.Remote), &out); err != nil {
		fail(w, 422, strings.TrimSpace(err.Error()+"\n"+tail(out.String(), 2000)))
		return
	}
	writeJSON(w, map[string]string{"output": tail(out.String(), 4000)})
}

func tail(s string, n int) string {
	if len(s) > n {
		return "…" + s[len(s)-n:]
	}
	return s
}
