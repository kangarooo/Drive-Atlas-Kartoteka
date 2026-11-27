package lrcat

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

// Known is a Lightroom catalog found on a drive, with the folders it
// manages mapped onto catalogued drives.
type Known struct {
	DriveID  string    `json:"drive"`
	Label    string    `json:"label"`
	Path     string    `json:"path"` // the .lrcat file on that drive
	Read     time.Time `json:"read"`
	Folders  []Mapped  `json:"folders"`
	Unmapped []string  `json:"unmapped,omitempty"` // folders on drives Drive Atlas doesn't know
	Error    string    `json:"error,omitempty"`
}

// Mapped is a Lightroom folder on a catalogued drive.
type Mapped struct {
	DriveID string `json:"drive"`
	Path    string `json:"path"` // catalog path on that drive ("" = the drive root)
}

func knownFile(store *catalog.Store) string { return filepath.Join(store.Home, "lightroom.json") }

// Load returns the Lightroom catalogs found earlier.
func Load(store *catalog.Store) []Known {
	b, err := os.ReadFile(knownFile(store))
	if err != nil {
		return nil
	}
	var ks []Known
	_ = json.Unmarshal(b, &ks)
	return ks
}

func save(store *catalog.Store, ks []Known) error {
	b, err := json.MarshalIndent(ks, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(knownFile(store), b, 0o644)
}

// Refresh reads every Lightroom catalog on the connected drives and
// remembers which folders they manage, so the warnings also work later
// while those drives are unplugged.
func Refresh(store *catalog.Store, roots ops.Roots) ([]Known, error) {
	old := Load(store)
	var out []Known
	seen := map[string]bool{}
	for _, d := range store.Drives() {
		root, online := roots[d.ID]
		es, _ := store.Entries(d.ID)
		for _, e := range es {
			if e.IsDir || e.Ext() != "lrcat" || strings.Contains(e.Path, "/.") {
				continue
			}
			key := d.ID + "|" + e.Path
			seen[key] = true
			if !online {
				for _, k := range old {
					if k.DriveID == d.ID && k.Path == e.Path {
						out = append(out, k) // keep what was read before
					}
				}
				continue
			}
			k := Known{DriveID: d.ID, Label: d.Label, Path: e.Path, Read: time.Now()}
			fs, err := Folders(filepath.Join(root, filepath.FromSlash(e.Path)))
			if err != nil {
				k.Error = err.Error()
			}
			for _, f := range fs {
				if m, ok := mapPath(store, roots, f.Path); ok {
					k.Folders = append(k.Folders, m)
				} else {
					k.Unmapped = append(k.Unmapped, f.Path)
				}
			}
			out = append(out, k)
		}
	}
	// Catalogs on drives that are no longer catalogued are dropped; others kept.
	for _, k := range old {
		if !seen[k.DriveID+"|"+k.Path] {
			if _, ok := store.Drive(k.DriveID); ok {
				out = append(out, k)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label+out[i].Path < out[j].Label+out[j].Path })
	return out, save(store, out)
}

// mapPath finds the catalogued drive and folder for an absolute path as
// Lightroom stores it – also when the catalog was made on another computer
// ("/Volumes/Weddings SSD/…" on a Mac, "E:/…" on Windows).
func mapPath(store *catalog.Store, roots ops.Roots, abs string) (Mapped, bool) {
	norm := func(p string) string {
		p = strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/")
		if runtime.GOOS != "linux" {
			p = strings.ToLower(p)
		}
		return p
	}
	a := norm(abs)
	best, bestLen := Mapped{}, -1
	try := func(id, root string) {
		r := norm(root)
		if r == "" {
			return
		}
		if a == r || strings.HasPrefix(a, r+"/") {
			if len(r) > bestLen {
				best, bestLen = Mapped{DriveID: id, Path: strings.TrimPrefix(strings.TrimPrefix(abs[len(r):], "/"), `\`)}, len(r)
				best.Path = strings.ReplaceAll(best.Path, `\`, "/")
			}
		}
	}
	for id, root := range roots {
		try(id, root)
	}
	for _, d := range store.Drives() {
		if _, on := roots[d.ID]; on {
			continue
		}
		if d.LastMount != "" {
			try(d.ID, path.Join(filepath.ToSlash(d.LastMount), d.ScanRoot))
		}
		if d.VolumeName != "" {
			try(d.ID, path.Join("/Volumes", d.VolumeName, d.ScanRoot)) // macOS
		}
	}
	// A Mac catalog seen from another computer: /Volumes/<name>/… → the drive with that volume name.
	if bestLen < 0 && strings.HasPrefix(a, norm("/Volumes/")) {
		rest := abs[len("/Volumes/"):]
		name, sub, _ := strings.Cut(rest, "/")
		for _, d := range store.Drives() {
			if strings.EqualFold(d.VolumeName, name) || strings.EqualFold(d.Label, name) {
				return Mapped{DriveID: d.ID, Path: strings.TrimPrefix(strings.TrimPrefix(sub, d.ScanRoot), "/")}, true
			}
		}
	}
	return best, bestLen >= 0
}

// Conflict is a plan step that would move a folder Lightroom manages.
type Conflict struct {
	Step    int    `json:"step"`
	Catalog string `json:"catalog"` // label:path of the .lrcat
	Folder  string `json:"folder"`
}

// Conflicts lists the steps of a plan that move, rename or remove a folder
// (or files in a folder) that a Lightroom catalog manages. Doing that
// outside Lightroom makes it show the photos as missing.
func Conflicts(store *catalog.Store, p ops.Plan) []Conflict {
	ks := Load(store)
	if len(ks) == 0 {
		return nil
	}
	var out []Conflict
	for i, s := range p.Steps {
		if s.Op == ops.OpCopy || s.Op == ops.OpMkdir || s.Status == ops.Done || s.Status == ops.Undone {
			continue // copies and new folders don't disturb Lightroom
		}
		from := s.From
		for _, k := range ks {
			for _, f := range k.Folders {
				if f.DriveID != s.Drive {
					continue
				}
				// The step's source is the folder, inside it, or a folder above it.
				if from == f.Path || strings.HasPrefix(from, f.Path+"/") || f.Path == "" ||
					strings.HasPrefix(f.Path, from+"/") {
					out = append(out, Conflict{Step: i + 1, Catalog: k.Label + ":" + k.Path, Folder: f.Path})
					goto next
				}
			}
		}
	next:
	}
	return out
}

// Describe explains conflicts in one message.
func Describe(cs []Conflict) string {
	if len(cs) == 0 {
		return ""
	}
	folders := map[string]bool{}
	cats := map[string]bool{}
	for _, c := range cs {
		folders[c.Folder] = true
		cats[c.Catalog] = true
	}
	var cl []string
	for c := range cats {
		cl = append(cl, c)
	}
	sort.Strings(cl)
	return fmt.Sprintf("%d steps move files in %d folders that the Lightroom catalog %s manages. "+
		"Lightroom would show those photos as missing. Move them inside Lightroom instead – or apply anyway "+
		"and use Lightroom's \"Find missing folder\" afterwards.", len(cs), len(folders), strings.Join(cl, ", "))
}
