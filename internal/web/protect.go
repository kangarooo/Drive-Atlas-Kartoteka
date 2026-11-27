package web

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/plugins"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/protect"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/publish"
)

func (s *server) handleProtectStatus(w http.ResponseWriter, r *http.Request) {
	ss, err := protect.BackupStatus(s.store, protect.StatusOptions{DriveID: r.URL.Query().Get("d"), All: r.URL.Query().Get("all") == "1"})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if ss == nil {
		ss = []protect.Shoot{}
	}
	writeJSON(w, map[string]any{"shoots": ss})
}

func (s *server) handleProtectHealth(w http.ResponseWriter, r *http.Request) {
	s.refresh(true)
	s.mu.Lock()
	devs := map[string]string{}
	for id, v := range s.online {
		devs[id] = v.Device
	}
	s.mu.Unlock()
	ws := protect.Health(s.store, protect.HealthOptions{Online: devs})
	if ws == nil {
		ws = []protect.Warning{}
	}
	writeJSON(w, map[string]any{"warnings": ws, "smart": protect.SmartAvailable(), "cards": s.cards()})
}

// cards lists connected volumes that look like camera cards (they have a
// DCIM folder), offered as offload sources.
func (s *server) cards() []map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]string{}
	seen := map[string]bool{}
	add := func(mount, label string) {
		if seen[mount] {
			return
		}
		if st, err := os.Stat(filepath.Join(mount, "DCIM")); err == nil && st.IsDir() {
			seen[mount] = true
			out = append(out, map[string]string{"path": mount, "label": label})
		}
	}
	for _, v := range s.unknown {
		add(v.MountPoint, v.Display())
	}
	for id, v := range s.online {
		if d, ok := s.store.Drive(id); ok && d.Folder == "" {
			add(v.MountPoint, d.Label)
		}
	}
	return out
}

func (s *server) targets(list []struct{ Drive, Folder string }) ([]protect.Target, error) {
	roots, err := ops.ConnectedRoots(s.store)
	if err != nil {
		return nil, err
	}
	var out []protect.Target
	for _, t := range list {
		root, ok := roots[t.Drive]
		if !ok {
			return nil, errors.New("a target drive is not connected")
		}
		out = append(out, protect.Target{DriveID: t.Drive, Root: root, Folder: t.Folder})
	}
	return out, nil
}

func (s *server) handleOffload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source  string
		Pattern string
		All     bool
		Targets []struct{ Drive, Folder string }
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	src, err := drives.ExpandPath(req.Source)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ts, err := s.targets(req.Targets)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	rep, err := protect.Offload(s.store, src, ts, protect.OffloadOptions{Pattern: req.Pattern, All: req.All})
	for _, t := range ts {
		s.invalidate(t.DriveID)
	}
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	var problems []string
	for _, f := range rep.Files {
		for i, st := range f.Status {
			if st != "copied" && st != "already there" && len(problems) < 100 {
				lbl := rep.Targets[min(i, len(rep.Targets)-1)].DriveID
				if d, ok := s.store.Drive(lbl); ok {
					lbl = d.Label
				}
				problems = append(problems, f.Rel+" → "+lbl+": "+st)
			}
		}
	}
	safe := rep.SafeEverywhere() && len(ts) >= 2
	plugins.Fire(s.store.Home, s.opt.Version, "offload-done", map[string]any{"source": rep.Source, "copied": rep.Copied,
		"present": rep.Present, "failed": rep.Failed, "safe": safe})
	rep.Files = nil // the list can be long; the problems are above
	writeJSON(w, map[string]any{"report": rep, "safe": safe, "problems": problems})
}

func (s *server) homeUnique(all bool) (protect.Unique, error) {
	home, err := drives.HomeDir()
	if err != nil {
		return protect.Unique{}, err
	}
	hd, ok := protect.HomeEntry(s.store, home)
	if !ok {
		return protect.Unique{}, errors.New("your home folder isn't catalogued yet: add “This computer – home folder” first")
	}
	return protect.Select(s.store, hd, protect.SelectOptions{All: all})
}

func (s *server) handleReinstallCheck(w http.ResponseWriter, r *http.Request) {
	u, err := s.homeUnique(r.URL.Query().Get("all") == "1")
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	cats := map[string]string{}
	for _, c := range protect.Categories {
		cats[c.ID] = c.Name
	}
	writeJSON(w, map[string]any{"unique": u, "categories": cats, "formats": protect.Formats})
}

// handleReinstallApps lists the installed programs with their data folders
// and whether the backup chosen (all=1: all files, else the smallest) saves them.
func (s *server) handleReinstallApps(w http.ResponseWriter, r *http.Request) {
	u, err := s.homeUnique(r.URL.Query().Get("all") == "1")
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	u = protect.WithApps(s.store, u, apps.List(), "")
	before, after := apps.Scripts(u.Apps)
	groups := map[string]string{}
	for i, a := range u.Apps {
		groups[strconv.Itoa(i)] = protect.Group(a)
	}
	writeJSON(w, map[string]any{"apps": u.Apps, "groups": groups, "scriptBefore": before, "scriptAfter": after})
}

func (s *server) handleReinstallBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Drive, Folder, Password, Remote, Format string
		All                                     bool
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	u, err := s.homeUnique(req.All)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	u = protect.WithApps(s.store, u, apps.List(), "")
	if req.Format == "" || req.Format == protect.FormatFolder {
		if req.Remote != "" || req.Password != "" {
			req.Format = protect.FormatVault
		} else {
			req.Format = protect.FormatFolder
		}
	}
	if req.Format != protect.FormatFolder {
		s.reinstallArchive(w, u, req.Drive, req.Folder, req.Password, req.Remote, req.Format)
		return
	}
	if req.Drive == u.DriveID {
		fail(w, 409, "choose another drive: a backup on the computer's own disk is lost with the reinstall")
		return
	}
	ts, err := s.targets([]struct{ Drive, Folder string }{{req.Drive, req.Folder}})
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	res, err := protect.BackupUnique(s.store, u, ts[0], nil)
	s.invalidate(req.Drive)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	writeJSON(w, res)
}

func (s *server) reinstallArchive(w http.ResponseWriter, u protect.Unique, drive, folder, password, remote, format string) {
	if format == protect.FormatVault && len(password) < 8 {
		fail(w, 400, "use a password of at least 8 characters")
		return
	}
	var dir string
	if remote == "" {
		if drive == u.DriveID {
			fail(w, 409, "choose another drive: a backup on the computer's own disk is lost with the reinstall")
			return
		}
		ts, err := s.targets([]struct{ Drive, Folder string }{{drive, folder}})
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
		dir = filepath.Join(ts[0].Root, filepath.FromSlash(ts[0].Folder))
	} else {
		if _, ok := publish.RcloneAvailable(); !ok {
			fail(w, 409, "rclone is not installed: get it from rclone.org and run “rclone config” once")
			return
		}
		cache, err := os.UserCacheDir()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		dir = filepath.Join(cache, "drive-atlas", "outgoing")
	}
	res, err := protect.BackupArchive(u, dir, format, password, nil)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	out := map[string]any{"file": res.File, "files": res.Files, "bytes": res.Bytes, "failed": res.Failed, "errors": res.Errors}
	if remote != "" {
		var log bytes.Buffer
		if err := publish.Rclone(res.File, remote, &log); err != nil {
			fail(w, 422, "upload failed (the encrypted file is still at "+res.File+"): "+err.Error())
			return
		}
		_ = os.Remove(res.File)
		out["uploaded"] = remote + "/" + filepath.Base(res.File)
	}
	writeJSON(w, out)
}

func (s *server) handleReinstallRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Dir, Password, To string
		Only              []string
		AcceptEdited      bool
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
	home, err := drives.HomeDir()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	opt := protect.RestoreOptions{Password: req.Password, Only: req.Only, AcceptEdited: req.AcceptEdited}
	if strings.TrimSpace(req.To) != "" {
		if opt.To, err = drives.ExpandPath(req.To); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	res, err := protect.RestoreAny(dir, home, opt)
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	writeJSON(w, res)
}

// handleBackupInspect lists what a backup holds, for the backup explorer.
func (s *server) handleBackupInspect(w http.ResponseWriter, r *http.Request) {
	var req struct{ Path, Password string }
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	p, err := drives.ExpandPath(req.Path)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	info, err := protect.Inspect(p, req.Password)
	if errors.Is(err, protect.ErrNeedPassword) {
		writeJSON(w, map[string]any{"needPassword": true})
		return
	}
	if err != nil {
		fail(w, 422, err.Error())
		return
	}
	writeJSON(w, info)
}

func (s *server) handleImage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action, Path, Device string
		Only                 []string
		Dry                  bool
	}
	if err := readJSON(r, &req); err != nil {
		fail(w, 400, "bad request")
		return
	}
	p, _ := drives.ExpandPath(req.Path)
	switch req.Action {
	case "mount":
		m, err := protect.MountImage(p)
		if err != nil {
			fail(w, 422, err.Error())
			return
		}
		var homes []protect.OldHome
		for _, v := range m.Volumes {
			homes = append(homes, protect.FindHomes(v)...)
		}
		s.refresh(true)
		writeJSON(w, map[string]any{"mounted": m, "homes": homes})
	case "unmount":
		if err := protect.UnmountImage(protect.Mounted{Device: req.Device, Image: p}); err != nil {
			fail(w, 422, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	case "unpack":
		out, err := protect.Unpack(p, filepath.Dir(p))
		if err != nil {
			fail(w, 422, err.Error())
			return
		}
		writeJSON(w, map[string]string{"image": out})
	case "homes":
		writeJSON(w, map[string]any{"homes": protect.FindHomes(p)})
	case "import":
		home, err := drives.HomeDir()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		res, err := protect.ImportHome(p, home, req.Only, req.Dry, nil)
		if err != nil {
			fail(w, 422, err.Error())
			return
		}
		writeJSON(w, res)
	default:
		fail(w, 400, "unknown action")
	}
}
