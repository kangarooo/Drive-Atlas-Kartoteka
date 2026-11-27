package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/diff"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/lrcat"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/organize"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/plugins"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/similar"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/tidy"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/versions"
)

// The clean-up views: suggestions, diffs and plans (see the ops package for
// the safety rules every change follows).

func (s *server) onlineSet() map[string]bool {
	s.refresh(false)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for id := range s.online {
		out[id] = true
	}
	return out
}

func (s *server) handleVersions(w http.ResponseWriter, r *http.Request) {
	fams, err := versions.Find(s.store, versions.Options{Online: s.onlineSet(), DriveID: r.URL.Query().Get("d"),
		AllKind: r.URL.Query().Get("all") == "1"})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if fams == nil {
		fams = []versions.Family{}
	}
	writeJSON(w, map[string]any{"families": fams})
}

func folderKey(m tidy.Match) string {
	return m.A.DriveID + "|" + m.A.Path + "|" + m.B.DriveID + "|" + m.B.Path
}

func flatKey(f tidy.Flat) string { return f.DriveID + "|" + f.Inner }

func (s *server) handleFolders(w http.ResponseWriter, r *http.Request) {
	ms, err := tidy.Compare(s.store, tidy.CompareOptions{Online: s.onlineSet(), DriveID: r.URL.Query().Get("d")})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	type mj struct {
		tidy.Match
		Key string `json:"key"`
	}
	out := []mj{}
	for _, m := range ms {
		out = append(out, mj{m, folderKey(m)})
	}
	writeJSON(w, map[string]any{"matches": out})
}

func (s *server) handleFlatten(w http.ResponseWriter, r *http.Request) {
	fl, err := tidy.FindFlatten(s.store, tidy.FlattenOptions{Online: s.onlineSet(), DriveID: r.URL.Query().Get("d")})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	type fj struct {
		tidy.Flat
		Key string `json:"key"`
	}
	out := []fj{}
	for _, f := range fl {
		out = append(out, fj{f, flatKey(f)})
	}
	writeJSON(w, map[string]any{"flats": out})
}

func (s *server) handleSimilar(w http.ResponseWriter, r *http.Request) {
	t, _ := strconv.Atoi(r.URL.Query().Get("t"))
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	gs, err := similar.Find(s.store, similar.Options{Threshold: t, Roots: roots, DriveID: r.URL.Query().Get("d")})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.mu.Lock()
	s.views = map[string]*view{} // fingerprints were saved into the catalog
	s.mu.Unlock()
	if gs == nil {
		gs = []similar.Group{}
	}
	if len(gs) > 300 {
		gs = gs[:300]
	}
	writeJSON(w, map[string]any{"groups": gs})
}

func (s *server) handlePairs(w http.ResponseWriter, r *http.Request) {
	pf, err := similar.Pairs(s.store, r.URL.Query().Get("d"))
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if pf == nil {
		pf = []similar.PairFolder{}
	}
	writeJSON(w, map[string]any{"folders": pf})
}

func (s *server) handleDiff(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	resolve := func(id, p string) (string, error) {
		d, ok := s.store.Drive(id)
		if !ok {
			return "", errors.New("unknown drive")
		}
		return s.absPath(d, p)
	}
	a, err := resolve(q.Get("da"), q.Get("pa"))
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	b, err := resolve(q.Get("db"), q.Get("pb"))
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	res, err := diff.Files(a, b)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	if len(res.Lines) > 3000 {
		res.Lines = res.Lines[:3000]
	}
	writeJSON(w, res)
}

type planJSON struct {
	ops.Plan
	State string         `json:"state"`
	Count map[string]int `json:"count"`
	Lines []string       `json:"lines"`
}

func (s *server) planJSON(p ops.Plan) planJSON {
	label := func(id string) string {
		if d, ok := s.store.Drive(id); ok {
			return d.Label
		}
		return id
	}
	j := planJSON{Plan: p, State: p.State(), Count: p.Counts()}
	for _, st := range p.Steps {
		j.Lines = append(j.Lines, ops.Describe(st, label))
	}
	return j
}

func (s *server) handlePlans(w http.ResponseWriter, r *http.Request) {
	ps, err := ops.List(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	out := []planJSON{}
	for _, p := range ps {
		out = append(out, s.planJSON(p))
	}
	writeJSON(w, map[string]any{"plans": out})
}

// handlePlanNew makes a plan from a suggestion, found again by its key so
// the plan always reflects the catalog as it is now.
func (s *server) handlePlanNew(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string `json:"kind"` // versions, merge, flatten
		Key  string `json:"key"`
		Mode string `json:"mode"` // versions: rename or collect
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	var p *ops.Plan
	switch req.Kind {
	case "versions":
		fams, err := versions.Find(s.store, versions.Options{AllKind: true})
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		for _, f := range fams {
			if f.Key == req.Key {
				pl := versions.Plan(f, req.Mode)
				p = &pl
			}
		}
	case "merge":
		ms, err := tidy.Compare(s.store, tidy.CompareOptions{Online: s.onlineSet()})
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		for _, m := range ms {
			if folderKey(m) == req.Key {
				pl := tidy.MergePlan(s.store, m)
				p = &pl
			}
		}
	case "flatten":
		fl, err := tidy.FindFlatten(s.store, tidy.FlattenOptions{})
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		for _, f := range fl {
			if flatKey(f) == req.Key {
				pl := tidy.FlattenPlan(s.store, f)
				p = &pl
			}
		}
	default:
		fail(w, 400, "unknown kind")
		return
	}
	if p == nil {
		fail(w, 404, "that suggestion is gone; search again")
		return
	}
	if len(p.Steps) == 0 {
		fail(w, 409, "nothing to do: the files are already where they belong")
		return
	}
	if err := ops.Check(*p); err != nil {
		fail(w, 409, err.Error())
		return
	}
	if err := ops.Save(s.store, p); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, s.planJSON(*p))
}

func (s *server) planAction(w http.ResponseWriter, r *http.Request, act string) {
	var req struct {
		ID    string `json:"id"`
		Dry   bool   `json:"dry"`
		Force bool   `json:"force"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	if act == "rm" {
		if err := ops.Remove(s.store, req.ID); err != nil {
			fail(w, 409, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
		return
	}
	p, err := ops.Load(s.store, req.ID)
	if err != nil {
		fail(w, 404, err.Error())
		return
	}
	s.mu.Lock()
	busy := s.scanning != nil && !s.scanning.Done
	s.mu.Unlock()
	if busy && !req.Dry {
		fail(w, 409, "a scan is running; wait until it is finished")
		return
	}
	if act == "apply" && !req.Dry && !req.Force {
		if cs := lrcat.Conflicts(s.store, p); len(cs) > 0 {
			writeJSON(w, map[string]any{"lightroom": lrcat.Describe(cs)})
			return
		}
	}
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	var res ops.Result
	if act == "undo" {
		res, err = ops.Undo(s.store, &p, roots)
	} else {
		res, err = ops.Apply(s.store, &p, roots, req.Dry)
	}
	if !req.Dry {
		for _, st := range p.Steps {
			s.invalidate(st.Drive)
			s.invalidate(st.Target())
		}
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if act == "apply" && !req.Dry && res.Done > 0 {
		plugins.Fire(s.store.Home, s.opt.Version, "plan-applied", map[string]any{"plan": p.ID, "kind": p.Kind, "title": p.Title,
			"done": res.Done, "waiting": res.Waiting, "failed": res.Failed})
	}
	writeJSON(w, map[string]any{"result": res, "plan": s.planJSON(p)})
}

func (s *server) handlePlanApply(w http.ResponseWriter, r *http.Request) { s.planAction(w, r, "apply") }
func (s *server) handlePlanUndo(w http.ResponseWriter, r *http.Request)  { s.planAction(w, r, "undo") }
func (s *server) handlePlanRm(w http.ResponseWriter, r *http.Request)    { s.planAction(w, r, "rm") }

func (s *server) handleMessy(w http.ResponseWriter, r *http.Request) {
	fs, err := organize.Messy(s.store, organize.SuggestOptions{Online: s.onlineSet(), DriveID: r.URL.Query().Get("d")})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if fs == nil {
		fs = []organize.Finding{}
	}
	writeJSON(w, map[string]any{"folders": fs})
}

// handleOrganize previews (or saves, with save) a rename or sort plan.
func (s *server) handleOrganize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Drive     string            `json:"drive"`
		Folder    string            `json:"folder"`
		Kind      string            `json:"kind"` // rename or sort
		Template  string            `json:"template"`
		Where     string            `json:"where"`
		Recursive bool              `json:"recursive"`
		Only      string            `json:"only"`
		Vars      map[string]string `json:"vars"`
		Save      bool              `json:"save"`
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	opt := organize.Options{Recursive: req.Recursive, Filter: req.Only, Vars: req.Vars}
	var p ops.Plan
	var err error
	if req.Kind == "sort" {
		p, err = organize.SortPlan(s.store, req.Drive, req.Folder, req.Template, req.Where, opt)
	} else {
		p, err = organize.RenamePlan(s.store, req.Drive, req.Folder, req.Template, opt)
	}
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	if req.Save {
		if len(p.Steps) == 0 {
			fail(w, 409, "nothing to do: every file already has that name or place")
			return
		}
		if err := ops.Save(s.store, &p); err != nil {
			fail(w, 500, err.Error())
			return
		}
	}
	writeJSON(w, s.planJSON(p))
}
