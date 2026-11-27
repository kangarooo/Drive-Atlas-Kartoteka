package web

import (
	"net/http"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/diskcheck"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/plugins"
)

type speedRun struct {
	SizeMB  int              `json:"sizeMB"`
	Phase   string           `json:"phase"`
	Done    float64          `json:"done"`
	Running bool             `json:"running"`
	Result  *diskcheck.Speed `json:"result,omitempty"`
	Verdict *diskcheck.Item  `json:"verdict,omitempty"`
	Error   string           `json:"error,omitempty"`
	Started time.Time        `json:"started"`
}

// latestHealthLocked returns the latest check of a drive, from memory or
// from its history (read once).
func (s *server) latestHealthLocked(id string) (diskcheck.Report, bool) {
	if s.health == nil {
		s.health = map[string]diskcheck.Report{}
	}
	if r, ok := s.health[id]; ok {
		return r, r.Level != ""
	}
	rs, _ := diskcheck.History(s.store, id)
	r := diskcheck.Report{}
	if rec, ok := diskcheck.Latest(rs); ok {
		r = diskcheck.Report{DriveID: id, Time: rec.Time, Level: rec.Level, Summary: rec.Summary, Items: rec.Items, Smart: rec.Smart}
	}
	s.health[id] = r
	return r, r.Level != ""
}

// startCheckLocked checks a drive in the background; record says whether
// to note the connection in its history (a drive plugged in now).
func (s *server) startCheckLocked(id string, v drives.Volume, record bool) {
	if s.checking == nil {
		s.checking = map[string]bool{}
	}
	if s.checking[id] {
		return
	}
	d, ok := s.store.Drive(id)
	if !ok {
		return
	}
	if !record && (d.Folder != "" || d.Role == "system") {
		return
	}
	s.checking[id] = true
	go func() {
		var r diskcheck.Report
		var checked bool
		if record {
			r, checked = diskcheck.OnConnect(s.store, d, v)
		} else if d.Folder == "" {
			r = diskcheck.Check(s.store, d, v, diskcheck.Options{})
			_ = diskcheck.RecordReport(s.store, r, v)
			checked = true
		}
		s.mu.Lock()
		delete(s.checking, id)
		if checked {
			if s.health == nil {
				s.health = map[string]diskcheck.Report{}
			}
			s.health[id] = r
		}
		s.mu.Unlock()
		if checked {
			plugins.Fire(s.store.Home, s.opt.Version, "drive-checked", map[string]any{"drive": d.ID, "label": d.Label, "level": r.Level, "summary": r.Summary})
		}
	}()
}

func (s *server) handleDriveHealth(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("d")
	d, ok := s.store.Drive(id)
	if !ok {
		fail(w, 404, "no such drive")
		return
	}
	rs, _ := diskcheck.History(s.store, id)
	s.mu.Lock()
	latest, has := s.latestHealthLocked(id)
	checking := s.checking[id]
	var sp *speedRun
	if run := s.speed[id]; run != nil {
		cp := *run
		sp = &cp
	}
	_, online := s.online[id]
	s.mu.Unlock()
	var report *diskcheck.Report
	if has {
		report = &latest
	}
	// Newest first, and without the per-check detail, to keep it small.
	hist := make([]diskcheck.Record, 0, len(rs))
	for i := len(rs) - 1; i >= 0 && len(hist) < 500; i-- {
		rec := rs[i]
		rec.Items = nil
		hist = append(hist, rec)
	}
	writeJSON(w, map[string]any{"drive": d, "online": online, "report": report, "checking": checking, "speed": sp,
		"history": hist, "stats": diskcheck.Summarize(rs), "smartctl": smartctlInstalled()})
}

func (s *server) handleDriveCheck(w http.ResponseWriter, r *http.Request) {
	var req struct{ D string }
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	s.refresh(true)
	s.mu.Lock()
	v, on := s.online[req.D]
	s.mu.Unlock()
	d, ok := s.store.Drive(req.D)
	if !ok || !on {
		fail(w, 409, "connect the drive first")
		return
	}
	rep := diskcheck.Check(s.store, d, v, diskcheck.Options{})
	_ = diskcheck.RecordReport(s.store, rep, v)
	s.mu.Lock()
	if s.health == nil {
		s.health = map[string]diskcheck.Report{}
	}
	s.health[req.D] = rep
	s.mu.Unlock()
	writeJSON(w, rep)
}

func (s *server) handleSpeedTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		D      string
		SizeMB int
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	if req.SizeMB <= 0 || req.SizeMB > 16384 {
		req.SizeMB = 256
	}
	s.refresh(true)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, on := s.online[req.D]
	d, ok := s.store.Drive(req.D)
	if !ok || !on {
		fail(w, 409, "connect the drive first")
		return
	}
	if d.Folder != "" {
		fail(w, 409, "a speed test is for drives, not folders")
		return
	}
	if s.speed == nil {
		s.speed = map[string]*speedRun{}
	}
	if run := s.speed[req.D]; run != nil && run.Running {
		fail(w, 409, "a speed test is already running on this drive")
		return
	}
	run := &speedRun{SizeMB: req.SizeMB, Running: true, Phase: "write", Started: time.Now()}
	s.speed[req.D] = run
	go func() {
		sp, err := diskcheck.SpeedTest(v.MountPoint, v.Free, req.SizeMB, func(phase string, done float64) {
			s.mu.Lock()
			run.Phase, run.Done = phase, done
			s.mu.Unlock()
		})
		if err == nil {
			_ = diskcheck.Append(s.store, req.D, diskcheck.Record{Event: "speed", Mount: v.MountPoint, Speed: &sp})
		}
		s.mu.Lock()
		run.Running = false
		if err != nil {
			run.Error = err.Error()
		} else {
			run.Result = &sp
			it := diskcheck.Judge(sp)
			run.Verdict = &it
		}
		s.mu.Unlock()
	}()
	writeJSON(w, map[string]any{"started": true})
}

func smartctlInstalled() bool { return diskcheck.SmartctlInstalled() }
