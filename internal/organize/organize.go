package organize

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
)

// Options select the files a plan works on.
type Options struct {
	Recursive bool              // also files in sub-folders
	Filter    string            // search words, e.g. "type:photo" or "ext:jpg,cr2"
	Vars      map[string]string // values for custom {fields}
}

// item is one file, or a RAW+JPEG(+sidecar) set that moves as one.
type item struct {
	files []catalog.Entry // main file first
	when  time.Time
	base  string // shared name without extension
}

func baseOf(p string) string { return strings.TrimSuffix(path.Base(p), path.Ext(p)) }

// sidecar files travel with their photo.
func sidecar(ext string) bool {
	return ext == "xmp" || ext == "pp3" || ext == "dop" || ext == "on1" || ext == "aae"
}

// collect gathers the files in folder, grouping files that share a base
// name in one folder (IMG_1.CR2 + IMG_1.JPG + IMG_1.xmp).
func collect(store *catalog.Store, driveID, folder string, opt Options) ([]item, error) {
	es, err := store.Entries(driveID)
	if err != nil {
		return nil, err
	}
	var q query.Query
	if strings.TrimSpace(opt.Filter) != "" {
		if q, err = query.Parse(opt.Filter); err != nil {
			return nil, err
		}
	}
	folder = strings.Trim(folder, "/")
	groups := map[string]*item{}
	var order []string
	for _, e := range es {
		if e.IsDir {
			continue
		}
		dir := e.Dir()
		if opt.Recursive {
			if folder != "" && dir != folder && !strings.HasPrefix(dir, folder+"/") {
				continue
			}
		} else if dir != folder {
			continue
		}
		key := dir + "\x00" + strings.ToLower(baseOf(e.Path))
		g := groups[key]
		if g == nil {
			g = &item{base: baseOf(e.Path)}
			groups[key] = g
			order = append(order, key)
		}
		g.files = append(g.files, e)
	}
	var out []item
	for _, k := range order {
		g := groups[k]
		// Main file: a photo (JPEG before RAW), else the first non-sidecar.
		sort.SliceStable(g.files, func(i, j int) bool { return rank(g.files[i]) < rank(g.files[j]) })
		main := g.files[0]
		if !q.Empty() && !anyMatch(q, g.files) {
			continue
		}
		t := time.Unix(main.ModTime, 0)
		for _, f := range g.files {
			if f.Taken != 0 {
				t = time.Unix(f.Taken, 0)
				break
			}
		}
		g.when = t
		out = append(out, *g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].when.Equal(out[j].when) {
			return out[i].when.Before(out[j].when)
		}
		return out[i].files[0].Path < out[j].files[0].Path
	})
	return out, nil
}

func rank(e catalog.Entry) int {
	ext := e.Ext()
	switch {
	case ext == "jpg" || ext == "jpeg":
		return 0
	case media.KindOf(ext) == media.KindRaw:
		return 1
	case sidecar(ext):
		return 3
	}
	return 2
}

func anyMatch(q query.Query, es []catalog.Entry) bool {
	for _, e := range es {
		if q.MatchEntry(e) {
			return true
		}
	}
	return false
}

func ctxFor(it item, seq int, label string, vars map[string]string) Context {
	main := it.files[0]
	dir := main.Dir()
	c := Context{Name: it.base, Ext: main.Ext(), Folder: path.Base(dir), Time: it.when, Seq: seq, Drive: label, Vars: vars}
	if dir == "" {
		c.Folder = label
	}
	if p := path.Dir(dir); p != "." && p != "" {
		c.Parent = path.Base(p)
	}
	for _, f := range it.files {
		if f.Camera != "" {
			c.Camera = f.Camera
			break
		}
	}
	return c
}

// RenamePlan renames the files of a folder by a name template (without
// extension: each file keeps its own). Numbers ({seq}) count per folder in
// date order; names that would clash get "-2", "-3".
func RenamePlan(store *catalog.Store, driveID, folder, tmpl string, opt Options) (ops.Plan, error) {
	d, ok := store.Drive(driveID)
	if !ok {
		return ops.Plan{}, errors.New("unknown drive")
	}
	if strings.Contains(tmpl, "/") {
		return ops.Plan{}, errors.New("a name template can't contain \"/\"; use sort to move files into folders")
	}
	if err := Check(tmpl, opt.Vars); err != nil {
		return ops.Plan{}, err
	}
	items, err := collect(store, driveID, folder, opt)
	if err != nil {
		return ops.Plan{}, err
	}
	p := ops.Plan{Kind: "rename", Title: fmt.Sprintf("Rename %s:%s to %s", d.Label, displayFolder(folder), tmpl)}
	taken := existing(store, driveID)
	// Every file being renamed gives up its name; the step order (and a
	// temporary name for swaps) makes sure no name is used twice at once.
	for _, it := range items {
		for _, f := range it.files {
			delete(taken, strings.ToLower(f.Path))
		}
	}
	seq := map[string]int{}
	for _, it := range items {
		dir := it.files[0].Dir()
		seq[dir]++
		base := Render(tmpl, ctxFor(it, seq[dir], d.Label, opt.Vars), false)
		newBase := unique(taken, dir, base, it.files)
		for _, f := range it.files {
			to := join(dir, newBase+path.Ext(f.Path))
			taken[strings.ToLower(to)] = true
			if to == f.Path {
				continue
			}
			p.Steps = append(p.Steps, ops.Step{Op: ops.OpMove, Drive: driveID, From: f.Path, To: to, Note: "renamed by template"})
		}
	}
	return orderSteps(p), nil
}

// Where SortPlan builds the new folders.
const (
	InFolder = "folder" // inside the folder being sorted (default)
	InParent = "parent" // next to it, in its parent folder
	InRoot   = "root"   // from the drive root
)

// SortPlan moves files into folders made from a pattern such as
// "{date:YYYY}/{date:YYYY-MM-DD}", built inside the folder being sorted,
// next to it (InParent) or from the drive root (InRoot). File names stay.
func SortPlan(store *catalog.Store, driveID, folder, pattern, where string, opt Options) (ops.Plan, error) {
	d, ok := store.Drive(driveID)
	if !ok {
		return ops.Plan{}, errors.New("unknown drive")
	}
	if err := Check(pattern, opt.Vars); err != nil {
		return ops.Plan{}, err
	}
	items, err := collect(store, driveID, folder, opt)
	if err != nil {
		return ops.Plan{}, err
	}
	base := strings.Trim(folder, "/")
	switch where {
	case InRoot:
		base = ""
	case InParent:
		if i := strings.LastIndex(base, "/"); i >= 0 {
			base = base[:i]
		} else {
			base = ""
		}
	}
	p := ops.Plan{Kind: "sort", Title: fmt.Sprintf("Sort %s:%s into %s", d.Label, displayFolder(folder), pattern)}
	taken := existing(store, driveID)
	seq := map[string]int{}
	for _, it := range items {
		dir := it.files[0].Dir()
		seq[dir]++
		target := join(base, Render(pattern, ctxFor(it, seq[dir], d.Label, opt.Vars), true))
		if target == dir {
			continue
		}
		for _, f := range it.files {
			delete(taken, strings.ToLower(f.Path))
		}
		newBase := unique(taken, target, it.base, it.files)
		for _, f := range it.files {
			to := join(target, newBase+path.Ext(f.Path))
			taken[strings.ToLower(to)] = true
			p.Steps = append(p.Steps, ops.Step{Op: ops.OpMove, Drive: driveID, From: f.Path, To: to,
				Note: "sorted by " + pattern})
		}
	}
	return withEmptiedFolders(store, p), nil
}

// withEmptiedFolders adds steps removing folders that the plan's moves
// leave empty. Folders that were empty before are left alone.
func withEmptiedFolders(store *catalog.Store, p ops.Plan) ops.Plan {
	if len(p.Steps) == 0 {
		return p
	}
	driveID := p.Steps[0].Drive
	moved := map[string]bool{}
	for _, st := range p.Steps {
		moved[st.From] = true
	}
	es, _ := store.Entries(driveID)
	keep := map[string]bool{}   // folders that still hold something
	losing := map[string]bool{} // folders a moved file came from
	for _, e := range es {
		if e.IsDir {
			continue
		}
		for d := e.Dir(); d != ""; d = parent(d) {
			if moved[e.Path] {
				losing[d] = true
			} else {
				keep[d] = true
			}
		}
	}
	for _, st := range p.Steps {
		for d := parent(st.To); d != ""; d = parent(d) {
			keep[d] = true // the new folders and their parents
		}
	}
	for _, e := range es {
		// A folder with an (empty) sub-folder that isn't going away stays.
		if e.IsDir && !losing[e.Path] {
			for d := e.Dir(); d != ""; d = parent(d) {
				keep[d] = true
			}
		}
	}
	var dirs []string
	for d := range losing {
		if !keep[d] {
			dirs = append(dirs, d)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs))) // deepest first
	for _, d := range dirs {
		p.Steps = append(p.Steps, ops.Step{Op: ops.OpRmdir, Drive: driveID, From: d, Note: "empty after sorting"})
	}
	return p
}

func parent(dir string) string {
	if i := strings.LastIndex(dir, "/"); i >= 0 {
		return dir[:i]
	}
	return ""
}

func displayFolder(f string) string {
	if f = strings.Trim(f, "/"); f == "" {
		return "/"
	}
	return f
}

func join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func existing(store *catalog.Store, driveID string) map[string]bool {
	es, _ := store.Entries(driveID)
	m := make(map[string]bool, len(es))
	for _, e := range es {
		m[strings.ToLower(e.Path)] = true
	}
	return m
}

// unique finds a base name in dir that none of the set's files clash with.
func unique(taken map[string]bool, dir, base string, files []catalog.Entry) string {
	try := func(b string) bool {
		for _, f := range files {
			if taken[strings.ToLower(join(dir, b+path.Ext(f.Path)))] {
				return false
			}
		}
		return true
	}
	if try(base) {
		return base
	}
	for n := 2; ; n++ {
		b := fmt.Sprintf("%s-%d", base, n)
		if try(b) {
			return b
		}
	}
}

// orderSteps puts renames in an order that never needs a name still in use:
// renames whose target is another step's source wait until that one moved.
// Cycles (a→b, b→a) go through a temporary name.
func orderSteps(p ops.Plan) ops.Plan {
	src := map[string]int{}
	for i, s := range p.Steps {
		src[strings.ToLower(s.From)] = i
	}
	done := make([]bool, len(p.Steps))
	var out []ops.Step
	left := len(p.Steps)
	for left > 0 {
		progress := false
		for i, s := range p.Steps {
			if done[i] {
				continue
			}
			if j, ok := src[strings.ToLower(s.To)]; ok && !done[j] && j != i {
				continue // its target is still occupied
			}
			out = append(out, s)
			done[i] = true
			left--
			progress = true
		}
		if progress {
			continue
		}
		// A cycle: park one file under a temporary name.
		for i, s := range p.Steps {
			if done[i] {
				continue
			}
			tmp := s.From + ".drive-atlas-renaming"
			out = append(out, ops.Step{Op: ops.OpMove, Drive: s.Drive, From: s.From, To: tmp, Note: "temporary name while renaming"})
			p.Steps[i].From = tmp
			src[strings.ToLower(tmp)] = i
			delete(src, strings.ToLower(s.From))
			break
		}
	}
	p.Steps = out
	return p
}

// ---------- suggestions ----------

// Finding is a folder that would benefit from sorting.
type Finding struct {
	DriveID string `json:"drive"`
	Label   string `json:"label"`
	Online  bool   `json:"online"`
	Folder  string `json:"folder"`
	Files   int    `json:"files"`
	Days    int    `json:"days"` // different capture days among the photos
	Reason  string `json:"reason"`
	Pattern string `json:"pattern"` // suggested sort pattern
	Where   string `json:"where"`   // where the new folders go: folder or parent
	Example string `json:"example"` // where the first file would go
}

var (
	reMessyName  = regexp.MustCompile(`(?i)^(new folder|untitled folder|nauja mape|jauna mape|neuer ordner|nouveau dossier)( ?\(\d+\)| \d+)?$|(?i)(^|[ _-])(copy|kopija|kopie)( ?\(?\d+\)?)?$|(?i)^(misc|stuff|temp|tmp|unsorted|nesakārtoti|dažādi|to sort|sort me|download(s)?)$`)
	reCameraDump = regexp.MustCompile(`(?i)^(dcim|\d{3}[a-z_]{5}|\d{3}canon|\d{3}nikon|\d{3}msdcf|\d{3}_fuji|\d{3}olymp|\d{3}gopro|camera|camera roll|import(ed)?|card)$`)
)

// SuggestOptions control Messy.
type SuggestOptions struct {
	Online  map[string]bool
	DriveID string
	MinDays int // photos from at least this many days in one folder (default 3)
}

// Messy finds folders that need sorting: photos from many different days in
// one folder (a card dump), camera folders like 100CANON outside a card,
// and folders with names like "New folder (3)", "copy" or "unsorted".
func Messy(store *catalog.Store, opt SuggestOptions) ([]Finding, error) {
	if opt.MinDays <= 0 {
		opt.MinDays = 3
	}
	var out []Finding
	for _, d := range store.Drives() {
		if opt.DriveID != "" && d.ID != opt.DriveID {
			continue
		}
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		type stat struct {
			files int
			days  map[string]bool
			first catalog.Entry
		}
		st := map[string]*stat{}
		var dirs []string
		for _, e := range es {
			if e.IsDir {
				continue
			}
			dir := e.Dir()
			s := st[dir]
			if s == nil {
				s = &stat{days: map[string]bool{}, first: e}
				st[dir] = s
				dirs = append(dirs, dir)
			}
			s.files++
			if media.IsPhoto(e.Ext()) {
				t := e.Taken
				if t == 0 {
					t = e.ModTime
				}
				s.days[time.Unix(t, 0).Format("2006-01-02")] = true
			}
		}
		sort.Strings(dirs)
		for _, dir := range dirs {
			s := st[dir]
			name := path.Base(dir)
			if dir == "" {
				name = ""
			}
			f := Finding{DriveID: d.ID, Label: d.Label, Online: opt.Online[d.ID], Folder: dir, Files: s.files, Days: len(s.days)}
			onCard := strings.Contains(strings.ToLower(dir), "dcim")
			switch {
			case dir != "" && reMessyName.MatchString(name):
				f.Reason = fmt.Sprintf("the name %q doesn't say what's inside", name)
			case len(s.days) >= opt.MinDays && s.files >= 20 && !onCard:
				f.Reason = fmt.Sprintf("photos from %d different days in one folder", len(s.days))
			case reCameraDump.MatchString(name) && !onCard && len(s.days) > 0:
				f.Reason = "a camera folder copied as it was"
			default:
				continue
			}
			f.Pattern, f.Where = "{date:YYYY}/{date:YYYY-MM-DD}", InFolder
			base := dir
			if len(s.days) <= 1 && dir != "" {
				// One day: give the folder itself a dated, clear name.
				f.Pattern, f.Where = "{date:YYYY-MM-DD}_{folder}", InParent
				base = parent(dir)
			}
			t := s.first.Taken
			if t == 0 {
				t = s.first.ModTime
			}
			f.Example = join(base, Render(f.Pattern, Context{Time: time.Unix(t, 0), Folder: name, Name: baseOf(s.first.Path)}, true)+"/"+s.first.Name())
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Files > out[j].Files })
	return out, nil
}
