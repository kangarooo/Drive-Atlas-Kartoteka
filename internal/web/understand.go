package web

import (
	"net/http"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/understand"
)

func (s *server) handleUnderstandInfo(w http.ResponseWriter, r *http.Request) {
	o := &understand.Ollama{}
	model, err := o.Available()
	info := map[string]any{"model": model}
	if err != nil {
		info["modelError"] = err.Error()
	}
	ws := understand.Words(s.store)
	if len(ws) > 40 {
		ws = ws[:40]
	}
	info["words"] = ws
	if dir, err := understand.DesktopIndexDir(); err == nil {
		info["indexDir"] = dir
	}
	writeJSON(w, info)
}

func (s *server) handleUnderstand(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AI    bool `json:"ai"`
		Limit int  `json:"limit"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	opt := understand.Options{Roots: roots, Limit: req.Limit}
	if req.AI {
		opt.Model = &understand.Ollama{}
	}
	res, err := understand.Run(s.store, opt)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	s.mu.Lock()
	s.views = map[string]*view{}
	s.mu.Unlock()
	writeJSON(w, res)
}

func (s *server) handleDesktopIndex(w http.ResponseWriter, r *http.Request) {
	res, err := understand.WriteDesktopIndex(s.store, "")
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	writeJSON(w, res)
}
