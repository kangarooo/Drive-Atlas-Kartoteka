package tidy

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

// folderFiles returns the files under dir on a drive, keyed by their path
// inside dir.
func folderFiles(store *catalog.Store, drive, dir string) map[string]catalog.Entry {
	es, _ := store.Entries(drive)
	out := map[string]catalog.Entry{}
	for _, e := range es {
		if !e.IsDir && strings.HasPrefix(e.Path, dir+"/") {
			out[strings.TrimPrefix(e.Path, dir+"/")] = e
		}
	}
	return out
}

// MergePlan brings every file of the other folder that the home folder
// lacks into the home folder: moved on the same drive, copied from another
// drive. A file that exists in both with different content is kept next to
// the home version as "name__from-<folder>_<date>.ext". Files already in the
// home folder are left where they are; nothing is deleted, so the other
// folder ends up holding only copies, which you can remove yourself.
func MergePlan(store *catalog.Store, m Match) ops.Plan {
	home, other := m.A, m.B
	if m.Keep == "b" {
		home, other = m.B, m.A
	}
	p := ops.Plan{Kind: "merge", Title: fmt.Sprintf("Merge %s:%s into %s:%s", other.Label, other.Path, home.Label, home.Path)}
	hf := folderFiles(store, home.DriveID, home.Path)
	of := folderFiles(store, other.DriveID, other.Path)
	homeNames := map[string]catalog.Entry{}
	for rel, e := range hf {
		homeNames[strings.ToLower(path.Base(rel))] = e
	}
	rels := make([]string, 0, len(of))
	for rel := range of {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	taken := map[string]bool{}
	for rel := range hf {
		taken[strings.ToLower(rel)] = true
	}
	op, toDrive := ops.OpMove, ""
	if other.DriveID != home.DriveID {
		op, toDrive = ops.OpCopy, home.DriveID
	}
	for _, rel := range rels {
		e := of[rel]
		if skipFile(e.Name()) {
			continue
		}
		he, same := hf[rel]
		if !same {
			he, same = homeNames[strings.ToLower(path.Base(rel))]
		}
		if same && sameContent(he, e) {
			continue // already there
		}
		to := path.Join(home.Path, rel)
		note := "missing in the home folder"
		if same || taken[strings.ToLower(path.Join(rel))] {
			ext := path.Ext(rel)
			date := time.Unix(e.ModTime, 0).Format("2006-01-02")
			to = path.Join(home.Path, strings.TrimSuffix(rel, ext)+"__from-"+safeName(path.Base(other.Path))+"_"+date+ext)
			note = "a different version of a file in the home folder; kept next to it"
		}
		if taken[strings.ToLower(strings.TrimPrefix(to, home.Path+"/"))] {
			continue // even the side name exists: leave it for a person to decide
		}
		taken[strings.ToLower(strings.TrimPrefix(to, home.Path+"/"))] = true
		p.Steps = append(p.Steps, ops.Step{Op: op, Drive: other.DriveID, From: e.Path, ToDrive: toDrive, To: to, Note: note})
	}
	return p
}

func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', ' ':
			return '-'
		}
		return r
	}, s)
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// ---------- flattening ----------

// Flat is a folder that is nested more than it needs to be.
type Flat struct {
	DriveID string   `json:"drive"`
	Label   string   `json:"label"`
	Online  bool     `json:"online"`
	Folder  string   `json:"folder"` // the folder that stays
	Inner   string   `json:"inner"`  // the deepest folder whose content moves up
	Levels  []string `json:"levels"` // folders that disappear, outermost first
	Items   int      `json:"items"`  // files and folders moved up
	Reason  string   `json:"reason"`
	After   string   `json:"after"` // example path after flattening
}

// Folders with a meaning of their own, never collapsed.
var protected = map[string]bool{
	"dcim": true, ".git": true, "node_modules": true, "raw": true, "raws": true, "edited": true, "edits": true,
	"export": true, "exports": true, "selects": true, "jpg": true, "jpeg": true, "originals": true, "proofs": true,
	"lightroom": true, "capture one": true, "previews": true, "cache": true, "src": true, "_versions": true,
	"private": true, "misc": true, "backup": true,
}

func isProtected(name string) bool {
	n := strings.ToLower(name)
	if protected[n] || strings.HasPrefix(n, ".") {
		return true
	}
	for _, suf := range []string{".lrdata", ".lrcat", ".app", ".photoslibrary", ".fcpbundle", ".cosessiondb", ".bundle", ".dvdmedia", ".aplibrary"} {
		if strings.HasSuffix(n, suf) {
			return true
		}
	}
	return false
}

// FlattenOptions control flatten suggestions.
type FlattenOptions struct {
	Online  map[string]bool
	DriveID string
}

var (
	reGeneric = regexp.MustCompile(`^(new folder|untitled folder|folder|nová složka|neue[rs]? ordner|jauna mape|nauja mape|nouveau dossier|nuova cartella|nueva carpeta|новая папка|files|extracted|unzipped|unpacked|archive|contents?)( ?\(\d+\)| \d+)?$`)
	reSuffix  = regexp.MustCompile(`([ _-](main|master|extracted|unzipped|files)|[ _-]?\(\d+\)| \d+)$`)
)

// twinName: the inner folder repeats the outer folder's name ("Shoot/Shoot",
// "repo/repo-main", "Photos/Photos (1)"), as unzipping often leaves behind.
func twinName(outer, inner string) bool {
	o := strings.ToLower(strings.TrimSpace(outer))
	i := strings.ToLower(strings.TrimSpace(inner))
	return o != "" && (i == o || reSuffix.ReplaceAllString(i, "") == reSuffix.ReplaceAllString(o, ""))
}

// genericName: a folder name that says nothing ("New folder (2)").
func genericName(name string) bool {
	return reGeneric.MatchString(strings.ToLower(strings.TrimSpace(name)))
}

// FindFlatten returns folder levels that can go: a folder inside a folder of
// the same name (often left by unzipping: "Shoot/Shoot"), or a folder with a
// name that says nothing ("New folder") holding the real content. A folder
// that just holds one other folder ("Weddings/Smith") is fine and stays.
func FindFlatten(store *catalog.Store, opt FlattenOptions) ([]Flat, error) {
	var out []Flat
	for _, d := range store.Drives() {
		if opt.DriveID != "" && d.ID != opt.DriveID {
			continue
		}
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		children := map[string][]catalog.Entry{}
		isDir := map[string]bool{}
		for _, e := range es {
			children[e.Dir()] = append(children[e.Dir()], e)
			if e.IsDir {
				isDir[e.Path] = true
			}
		}
		dirs := make([]string, 0, len(isDir))
		for p := range isDir {
			dirs = append(dirs, p)
		}
		sort.Strings(dirs)
		for _, inner := range dirs {
			outer := parent(inner)
			name := path.Base(inner)
			if outer == "" || isProtected(name) || isProtected(path.Base(outer)) {
				continue
			}
			twin := twinName(path.Base(outer), name)
			generic := genericName(name)
			if !twin && !generic {
				continue
			}
			// Other things next to the inner folder must not clash with what
			// moves up.
			names := map[string]bool{}
			alone := true
			for _, k := range children[outer] {
				if k.Path == inner || skipFile(k.Name()) {
					continue
				}
				alone = false
				names[strings.ToLower(k.Name())] = true
			}
			clash := false
			for _, k := range children[inner] {
				clash = clash || names[strings.ToLower(k.Name())]
			}
			if clash || len(children[inner]) == 0 {
				continue
			}
			f := Flat{DriveID: d.ID, Label: d.Label, Online: opt.Online[d.ID], Folder: outer, Inner: inner,
				Levels: []string{inner}, Items: len(children[inner]), After: example(children[inner], inner, outer)}
			switch {
			case twin && alone:
				f.Reason = "a folder inside a folder of the same name (often left by unzipping)"
			case twin:
				f.Reason = "a folder of the same name inside it; its content can move up without name clashes"
			case alone:
				f.Reason = fmt.Sprintf("%q says nothing; its content can move up", name)
			default:
				f.Reason = fmt.Sprintf("%q says nothing; its content can move up without name clashes", name)
			}
			out = append(out, f)
		}
	}
	// Report the outermost level of a "X/X/X" chain first; after applying it
	// the next one shows up.
	var kept []Flat
	taken := map[string]bool{}
	for _, f := range out {
		if taken[f.DriveID+"\x00"+f.Folder] {
			continue
		}
		taken[f.DriveID+"\x00"+f.Inner] = true
		kept = append(kept, f)
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Label != kept[j].Label {
			return kept[i].Label < kept[j].Label
		}
		return kept[i].Folder < kept[j].Folder
	})
	return kept, nil
}

func example(kids []catalog.Entry, inner, outer string) string {
	for _, k := range kids {
		return path.Join(outer, strings.TrimPrefix(k.Path, inner+"/"))
	}
	return outer
}

// FlattenPlan moves the content of the inner folder up into the folder that
// stays, then removes the now empty levels.
func FlattenPlan(store *catalog.Store, f Flat) ops.Plan {
	p := ops.Plan{Kind: "flatten", Title: fmt.Sprintf("Flatten %s:%s", f.Label, f.Folder)}
	es, _ := store.Entries(f.DriveID)
	var kids []string
	for _, e := range es {
		if e.Dir() == f.Inner {
			kids = append(kids, e.Path)
		}
	}
	sort.Strings(kids)
	for _, k := range kids {
		p.Steps = append(p.Steps, ops.Step{Op: ops.OpMove, Drive: f.DriveID, From: k,
			To: path.Join(f.Folder, path.Base(k)), Note: "moved up one level"})
	}
	for i := len(f.Levels) - 1; i >= 0; i-- {
		p.Steps = append(p.Steps, ops.Step{Op: ops.OpRmdir, Drive: f.DriveID, From: f.Levels[i], Note: "now empty"})
	}
	return p
}
