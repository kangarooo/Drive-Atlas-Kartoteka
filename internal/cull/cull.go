// Package cull rates and labels photos – stars, rejects and colour labels –
// and keeps the catalog and the XMP sidecars (which Lightroom, Capture One,
// darktable and others read) in step. Photos on unplugged drives can be
// rated too: the sidecars are written when the drive is connected again.
// Every change is logged and can be undone.
package cull

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/xmp"
)

// Change is a requested change; nil fields stay as they are.
type Change struct {
	Rating *int    // 0 none, 1–5, -1 reject
	Label  *string // "" none, or one of xmp.Labels
}

// LogRecord is one change, for undo.
type LogRecord struct {
	Time      time.Time `json:"time"`
	Session   string    `json:"session"`
	Drive     string    `json:"drive"`
	Path      string    `json:"path"`
	OldRating int       `json:"oldRating"`
	OldLabel  string    `json:"oldLabel"`
	OldPend   bool      `json:"oldPending,omitempty"`
	Sidecar   string    `json:"sidecar,omitempty"` // written sidecar (absolute)
	OldXMP    *string   `json:"oldXmp,omitempty"`  // its content before ("" = it didn't exist)
	Undone    bool      `json:"undone,omitempty"`
}

func logPath(store *catalog.Store) string { return filepath.Join(store.Home, "cull-log.jsonl") }

// Result of setting a rating or label.
type Result struct {
	Rating  int    `json:"rating"`
	Label   string `json:"label"`
	Written bool   `json:"written"` // the sidecar was written now
	Pending bool   `json:"pending"` // the drive is unplugged: written when it is connected
	Sidecar string `json:"sidecar,omitempty"`
}

// Set changes a photo's rating and/or label in the catalog and, when the
// drive is connected (root != ""), in its XMP sidecar right away.
func Set(store *catalog.Store, driveID, rel, root, session string, c Change) (Result, error) {
	if c.Rating != nil && (*c.Rating < -1 || *c.Rating > 5) {
		return Result{}, errors.New("a rating is 0–5, or -1 for rejected")
	}
	if c.Label != nil && *c.Label != "" && !validLabel(*c.Label) {
		return Result{}, errors.New("a label is Red, Yellow, Green, Blue or Purple")
	}
	es, err := store.Entries(driveID)
	if err != nil {
		return Result{}, err
	}
	list := append([]catalog.Entry(nil), es...)
	idx := -1
	for i, e := range list {
		if e.Path == rel && !e.IsDir {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Result{}, errors.New("no such photo in the catalog")
	}
	e := &list[idx]
	rec := LogRecord{Time: time.Now(), Session: session, Drive: driveID, Path: rel, OldRating: e.Rating, OldLabel: e.Label, OldPend: e.XMPPending}
	if c.Rating != nil {
		e.Rating = *c.Rating
	}
	if c.Label != nil {
		e.Label = canonLabel(*c.Label)
	}
	res := Result{Rating: e.Rating, Label: e.Label}
	if root != "" {
		p, old, err := writeSidecar(root, *e)
		if err != nil {
			return res, err
		}
		rec.Sidecar, rec.OldXMP = p, &old
		e.XMPPending = false
		res.Written, res.Sidecar = true, p
	} else {
		e.XMPPending = true
		res.Pending = true
	}
	// Keep the RAW+JPEG partner in step in the catalog (one sidecar serves both).
	base := strings.TrimSuffix(rel, path.Ext(rel))
	for i := range list {
		if i != idx && !list[i].IsDir && strings.TrimSuffix(list[i].Path, path.Ext(list[i].Path)) == base && media.IsPhoto(list[i].Ext()) {
			list[i].Rating, list[i].Label, list[i].XMPPending = e.Rating, e.Label, e.XMPPending
		}
	}
	if err := store.SaveEntries(driveID, list); err != nil {
		return res, err
	}
	return res, appendLog(store, rec)
}

func validLabel(l string) bool {
	for _, x := range xmp.Labels {
		if strings.EqualFold(x, l) {
			return true
		}
	}
	return false
}

func canonLabel(l string) string {
	for _, x := range xmp.Labels {
		if strings.EqualFold(x, l) {
			return x
		}
	}
	return ""
}

// writeSidecar puts a catalog entry's rating and label into its sidecar,
// keeping the rest of the sidecar (and the keywords) as they are.
func writeSidecar(root string, e catalog.Entry) (string, string, error) {
	photo := filepath.Join(root, filepath.FromSlash(e.Path))
	return xmp.Write(photo, xmp.Meta{Rating: e.Rating, Label: e.Label})
}

func appendLog(store *catalog.Store, r LogRecord) error {
	f, err := os.OpenFile(logPath(store), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(r)
}

func readLog(store *catalog.Store) ([]LogRecord, error) {
	f, err := os.Open(logPath(store))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []LogRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var r LogRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out, sc.Err()
}

// SyncResult reports written pending sidecars.
type SyncResult struct {
	Written int      `json:"written"`
	Waiting int      `json:"waiting"` // on drives still unplugged
	Failed  int      `json:"failed"`
	Errors  []string `json:"errors,omitempty"`
}

// Sync writes the sidecars of photos rated while their drive was unplugged,
// for the drives that are connected now.
func Sync(store *catalog.Store, roots map[string]string) (SyncResult, error) {
	var res SyncResult
	for _, d := range store.Drives() {
		es, err := store.Entries(d.ID)
		if err != nil {
			return res, err
		}
		var list []catalog.Entry
		changed := false
		for i, e := range es {
			if !e.XMPPending {
				continue
			}
			root, ok := roots[d.ID]
			if !ok {
				res.Waiting++
				continue
			}
			if list == nil {
				list = append([]catalog.Entry(nil), es...)
			}
			if _, _, err := writeSidecar(root, e); err != nil {
				res.Failed++
				res.Errors = append(res.Errors, d.Label+":"+e.Path+": "+err.Error())
				continue
			}
			list[i].XMPPending = false
			res.Written++
			changed = true
		}
		if changed {
			if err := store.SaveEntries(d.ID, list); err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

// UndoResult reports an undo.
type UndoResult struct {
	Undone  int `json:"undone"`
	Waiting int `json:"waiting"` // sidecars on unplugged drives, not restored yet
}

// Undo reverses the changes of a session (newest first): the catalog gets
// its old values back and sidecars their old content (a sidecar that didn't
// exist before is removed).
func Undo(store *catalog.Store, session string, roots map[string]string) (UndoResult, error) {
	recs, err := readLog(store)
	if err != nil {
		return UndoResult{}, err
	}
	var res UndoResult
	byDrive := map[string][]catalog.Entry{}
	for i := len(recs) - 1; i >= 0; i-- {
		r := &recs[i]
		if r.Session != session || r.Undone {
			continue
		}
		if r.Sidecar != "" && r.OldXMP != nil {
			if _, ok := roots[r.Drive]; !ok {
				res.Waiting++
				continue
			}
			if *r.OldXMP == "" {
				_ = os.Remove(r.Sidecar)
			} else if err := os.WriteFile(r.Sidecar, []byte(*r.OldXMP), 0o644); err != nil {
				return res, err
			}
		}
		list, ok := byDrive[r.Drive]
		if !ok {
			es, err := store.Entries(r.Drive)
			if err != nil {
				return res, err
			}
			list = append([]catalog.Entry(nil), es...)
		}
		base := strings.TrimSuffix(r.Path, path.Ext(r.Path))
		for j := range list {
			if !list[j].IsDir && strings.TrimSuffix(list[j].Path, path.Ext(list[j].Path)) == base {
				list[j].Rating, list[j].Label, list[j].XMPPending = r.OldRating, r.OldLabel, r.OldPend
			}
		}
		byDrive[r.Drive] = list
		r.Undone = true
		res.Undone++
	}
	for id, list := range byDrive {
		if err := store.SaveEntries(id, list); err != nil {
			return res, err
		}
	}
	// Rewrite the log with the undone marks.
	tmp := logPath(store) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return res, err
	}
	enc := json.NewEncoder(f)
	for _, r := range recs {
		_ = enc.Encode(r)
	}
	f.Close()
	return res, os.Rename(tmp, logPath(store))
}

// Sessions lists culling sessions, newest first, with how many changes each made.
func Sessions(store *catalog.Store) ([]SessionInfo, error) {
	recs, err := readLog(store)
	if err != nil {
		return nil, err
	}
	m := map[string]*SessionInfo{}
	var order []string
	for _, r := range recs {
		s := m[r.Session]
		if s == nil {
			s = &SessionInfo{ID: r.Session, Start: r.Time}
			m[r.Session] = s
			order = append(order, r.Session)
		}
		s.End = r.Time
		if r.Undone {
			s.Undone++
		} else {
			s.Changes++
		}
	}
	out := make([]SessionInfo, 0, len(order))
	for i := len(order) - 1; i >= 0; i-- {
		out = append(out, *m[order[i]])
	}
	return out, nil
}

// SessionInfo summarises a culling session.
type SessionInfo struct {
	ID      string    `json:"id"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Changes int       `json:"changes"`
	Undone  int       `json:"undone"`
}

// NewSession returns an ID for a culling session.
func NewSession() string { return time.Now().Format("20060102-150405") }

// ReadSidecars fills Rating and Label of photo entries from the XMP
// sidecars found among the entries (used while scanning). Entries with
// changes not yet written to their sidecar keep the catalog's values.
func ReadSidecars(root string, entries []catalog.Entry) {
	side := map[string]string{} // photo base (lower) -> sidecar path
	for _, e := range entries {
		if e.IsDir || e.Ext() != "xmp" {
			continue
		}
		p := e.Path[:len(e.Path)-4] // strip ".xmp"
		base := strings.ToLower(strings.TrimSuffix(p, path.Ext(p)))
		if media.IsPhoto(strings.TrimPrefix(strings.ToLower(path.Ext(p)), ".")) {
			side[base] = e.Path // IMG_1.CR2.xmp
		} else {
			side[strings.ToLower(p)] = e.Path // IMG_1.xmp
		}
	}
	if len(side) == 0 {
		return
	}
	for i := range entries {
		e := &entries[i]
		if e.IsDir || e.XMPPending || !media.IsPhoto(e.Ext()) {
			continue
		}
		sp, ok := side[strings.ToLower(strings.TrimSuffix(e.Path, path.Ext(e.Path)))]
		if !ok {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(sp)))
		if err != nil {
			continue
		}
		m := xmp.Parse(string(b))
		e.Rating, e.Label = m.Rating, canonLabel(m.Label)
		if len(m.Keywords) > 0 {
			var kw []string
			for _, k := range m.Keywords {
				kw = append(kw, strings.ReplaceAll(strings.ToLower(strings.TrimSpace(k)), " ", "-"))
			}
			e.Tags = media.MergeTags(strings.Fields(e.Tags), kw)
		}
	}
}
