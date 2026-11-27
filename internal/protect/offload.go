// Package protect keeps photos safe: offloading memory cards to two drives
// at once with checksums, showing which shoots exist on only one drive,
// warning about drives that are full, failing or forgotten, and backing up
// what is only on this computer before a reinstall.
package protect

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/organize"
)

// Target is a folder on a catalogued, connected drive.
type Target struct {
	DriveID string `json:"drive"`
	Root    string `json:"-"`      // where the drive's catalog paths start
	Folder  string `json:"folder"` // folder on the drive, e.g. "Imports"
}

// OffloadOptions control an offload.
type OffloadOptions struct {
	Pattern  string // sub-folders by capture date, e.g. "{date:YYYY}/{date:YYYY-MM-DD}" ("" = keep the card's layout)
	All      bool   // all files, not only photos and videos
	Progress func(done, total int, name string)
}

// Copied is one file of an offload.
type Copied struct {
	Source string   `json:"source"`
	Rel    string   `json:"rel"` // path inside each target folder
	Size   int64    `json:"size"`
	SHA256 string   `json:"sha256"`
	Status []string `json:"status"` // per target: "copied", "already there", or an error
}

// Report is the result of an offload, also saved in the catalog.
type Report struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Source  string    `json:"source"`
	Targets []Target  `json:"targets"`
	Files   []Copied  `json:"files"`
	Copied  int       `json:"copied"`
	Present int       `json:"present"` // already safely there
	Failed  int       `json:"failed"`
	Bytes   int64     `json:"bytes"`
}

// SafeEverywhere reports whether every file is verified on every target,
// i.e. the card may be formatted.
func (r Report) SafeEverywhere() bool { return r.Failed == 0 && len(r.Files) > 0 }

// Card files that are camera bookkeeping, not pictures.
func cardJunk(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(n, ".") || n == "thumbs.db" || strings.HasSuffix(n, ".thm") || strings.HasSuffix(n, ".ctg") ||
		n == "misc" || strings.HasSuffix(n, ".lrv") || strings.HasSuffix(n, ".bin") || strings.HasSuffix(n, ".dat")
}

func wanted(name string, all bool) bool {
	if all {
		return true
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	k := media.KindOf(ext)
	return k == media.KindImage || k == media.KindRaw || k == media.KindVideo || k == media.KindAudio || ext == "xmp"
}

// Offload copies the pictures (and videos) of a memory card – or any
// folder – to every target, checks each copy against a SHA-256 of the
// original, and records everything. Nothing on the card is changed. Files
// already present and identical at a target are skipped, so an interrupted
// offload can simply be run again.
func Offload(store *catalog.Store, src string, targets []Target, opt OffloadOptions) (Report, error) {
	if len(targets) == 0 {
		return Report{}, errors.New("give at least one target (two drives are safer)")
	}
	src, err := filepath.Abs(src)
	if err != nil {
		return Report{}, err
	}
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return Report{}, fmt.Errorf("%s is not a folder", src)
	}
	for i, t := range targets {
		dst := filepath.Join(t.Root, filepath.FromSlash(t.Folder))
		if inside(dst, src) || inside(src, dst) {
			return Report{}, errors.New("a target can't be on the card itself")
		}
		for j := 0; j < i; j++ {
			if targets[j].DriveID == t.DriveID {
				return Report{}, errors.New("the two targets are on the same drive; use two different drives so one can fail")
			}
		}
	}
	type srcFile struct {
		path, rel string
		size      int64
		when      time.Time
	}
	var files []srcFile
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != src && cardJunk(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || cardJunk(d.Name()) || !wanted(d.Name(), opt.All) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		f := srcFile{path: p, rel: filepath.ToSlash(rel), size: info.Size(), when: info.ModTime()}
		if m, err := media.ReadMeta(p); err == nil && !m.Taken.IsZero() {
			f.when = m.Taken
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	if len(files) == 0 {
		return Report{}, errors.New("no pictures or videos found on " + src)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	rep := Report{ID: time.Now().Format("20060102-150405"), Time: time.Now(), Source: src, Targets: targets}
	added := make([][]catalog.Entry, len(targets))
	for i, f := range files {
		rel := f.rel
		if opt.Pattern != "" {
			dir := organize.Render(opt.Pattern, organize.Context{Time: f.when, Name: strings.TrimSuffix(path.Base(rel), path.Ext(rel)),
				Ext: strings.TrimPrefix(path.Ext(rel), "."), Folder: path.Base(path.Dir(rel))}, true)
			rel = dir + "/" + path.Base(rel)
		}
		c := Copied{Source: f.path, Rel: rel, Size: f.size}
		sum, err := hashFile(f.path)
		if err != nil {
			c.Status = []string{"can't read the card: " + err.Error()}
			rep.Failed++
			rep.Files = append(rep.Files, c)
			continue
		}
		c.SHA256 = sum
		ok := true
		for ti, t := range targets {
			dst := filepath.Join(t.Root, filepath.FromSlash(t.Folder), filepath.FromSlash(rel))
			st, err := copyVerified(f.path, dst, sum)
			if err != nil {
				st = "failed: " + err.Error()
				ok = false
			} else if st == "copied" {
				catRel := path.Join(strings.Trim(t.Folder, "/"), rel)
				added[ti] = append(added[ti], catalog.Entry{Path: catRel, Size: f.size, ModTime: f.when.Unix(), Hash: sum})
			}
			c.Status = append(c.Status, st)
		}
		switch {
		case !ok:
			rep.Failed++
		case allEqual(c.Status, "already there"):
			rep.Present++
		default:
			rep.Copied++
			rep.Bytes += f.size
		}
		rep.Files = append(rep.Files, c)
		if opt.Progress != nil {
			opt.Progress(i+1, len(files), rel)
		}
	}
	for ti, t := range targets {
		if len(added[ti]) > 0 {
			_ = addToCatalog(store, t.DriveID, added[ti])
		}
	}
	_ = saveReport(store, rep)
	return rep, nil
}

func allEqual(ss []string, v string) bool {
	for _, s := range ss {
		if s != v {
			return false
		}
	}
	return true
}

func inside(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyVerified copies src to dst unless an identical file is there already,
// then reads the copy back and compares its SHA-256 with the original's.
// A different file with the same name is never overwritten.
func copyVerified(src, dst, sum string) (string, error) {
	if st, err := os.Stat(dst); err == nil {
		if st.IsDir() {
			return "", errors.New("a folder has that name")
		}
		if got, err := hashFile(dst); err == nil && got == sum {
			return "already there", nil
		}
		return "", errors.New("a different file with this name is already there; not overwritten")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	info, _ := in.Stat()
	tmp := dst + ".drive-atlas-part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		if got, herr := hashFile(tmp); herr != nil || got != sum {
			err = errors.New("the copy doesn't match the original (checksum differs)")
		}
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	if info != nil {
		_ = os.Chtimes(tmp, info.ModTime(), info.ModTime())
	}
	if _, err := os.Stat(dst); err == nil {
		os.Remove(tmp)
		return "", errors.New("the target appeared while copying; not overwritten")
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return "copied", nil
}

// addToCatalog adds new files (and their folders) to a drive's file list.
func addToCatalog(store *catalog.Store, driveID string, add []catalog.Entry) error {
	es, err := store.Entries(driveID)
	if err != nil {
		return err
	}
	out := append([]catalog.Entry(nil), es...)
	have := map[string]bool{}
	for _, e := range out {
		have[e.Path] = true
	}
	now := time.Now().Unix()
	for _, e := range add {
		for d := path.Dir(e.Path); d != "." && d != "/" && d != ""; d = path.Dir(d) {
			if !have[d] {
				out = append(out, catalog.Entry{Path: d, IsDir: true, ModTime: now})
				have[d] = true
			}
		}
		if !have[e.Path] {
			out = append(out, e)
			have[e.Path] = true
		}
	}
	if err := store.SaveEntries(driveID, out); err != nil {
		return err
	}
	var files int
	var total uint64
	for _, e := range out {
		if !e.IsDir {
			files++
			total += uint64(e.Size)
		}
	}
	return store.UpdateDrive(driveID, func(d *catalog.Drive) { d.FileCount, d.TotalBytes = files, total })
}

func saveReport(store *catalog.Store, r Report) error {
	dir := filepath.Join(store.Home, "offloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, r.ID+".json"), b, 0o644)
}

// Reports lists earlier offloads, newest first.
func Reports(store *catalog.Store) []Report {
	ents, _ := os.ReadDir(filepath.Join(store.Home, "offloads"))
	var out []Report
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(store.Home, "offloads", e.Name()))
		if err != nil {
			continue
		}
		var r Report
		if json.Unmarshal(b, &r) == nil {
			r.Files = nil // summaries only
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}
