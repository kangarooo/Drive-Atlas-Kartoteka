// Package similar finds photos that look the same although the files
// differ – resized, re-exported, re-compressed or lightly edited copies –
// using the visual fingerprints stored in the catalog. A RAW file and the
// JPEG shot with it (IMG_0001.CR2 + IMG_0001.JPG) count as one photo.
package similar

import (
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// Photo is one member of a group of similar photos.
type Photo struct {
	DriveID string `json:"drive"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Pair    string `json:"pair,omitempty"` // the RAW or JPEG shot together with it
	Size    int64  `json:"size"`
	Taken   int64  `json:"taken,omitempty"`
	ModTime int64  `json:"mtime"`
	Online  bool   `json:"online"`
	Thumb   bool   `json:"thumb"`
	Dist    int    `json:"dist"` // bits different from the group's first photo
	Exact   bool   `json:"exact,omitempty"`
}

// Group is a set of photos that look alike.
type Group struct {
	Photos []Photo `json:"photos"`
	Note   string  `json:"note"`
}

// Options control the search.
type Options struct {
	Threshold int               // bits that may differ (default 6; 0-3 = nearly identical, 10 = loose)
	Roots     map[string]string // connected drives: missing fingerprints are made for these
	DriveID   string            // only groups with a photo on this drive
	Progress  func(done, total int)
}

type unit struct {
	drive string
	idx   int    // index of the main file (JPEG if paired)
	pair  string // path of the paired file
	hash  uint64
}

// Fingerprints makes the missing visual fingerprints for the photos on the
// connected drives and saves them. It returns how many were made.
func Fingerprints(store *catalog.Store, roots map[string]string, progress func(done, total int)) int {
	type job struct {
		drive string
		idx   int
		path  string
		ext   string
	}
	var jobs []job
	lists := map[string][]catalog.Entry{}
	for id, root := range roots {
		es, err := store.Entries(id)
		if err != nil {
			continue
		}
		cp := append([]catalog.Entry(nil), es...)
		lists[id] = cp
		for i, e := range cp {
			if e.IsDir || e.PHash != "" || !media.Decodable(e.Ext()) {
				continue
			}
			jobs = append(jobs, job{id, i, filepath.Join(root, filepath.FromSlash(e.Path)), e.Ext()})
		}
	}
	if len(jobs) == 0 {
		return 0
	}
	var mu sync.Mutex
	made, done := 0, 0
	ch := make(chan job)
	var wg sync.WaitGroup
	n := runtime.NumCPU()
	if n > 8 {
		n = 8
	}
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				img, _, err := media.Preview(j.path, j.ext, 64)
				mu.Lock()
				if err == nil {
					lists[j.drive][j.idx].PHash = media.FormatFingerprint(media.Fingerprint(img))
					made++
				}
				done++
				if progress != nil && done%25 == 0 {
					progress(done, len(jobs))
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	if made > 0 {
		for id, es := range lists {
			_ = store.SaveEntries(id, es)
		}
	}
	return made
}

// usable rejects fingerprints of blank or flat pictures, which all look alike.
func usable(h uint64) bool {
	n := 0
	for x := h; x != 0; x &= x - 1 {
		n++
	}
	return n >= 4 && n <= 60
}

func base(p string) string { return strings.ToLower(strings.TrimSuffix(p, path.Ext(p))) }

func isJPEG(ext string) bool { return ext == "jpg" || ext == "jpeg" || ext == "jpe" }

// Find returns groups of similar photos, biggest groups first.
func Find(store *catalog.Store, opt Options) ([]Group, error) {
	if opt.Threshold <= 0 {
		opt.Threshold = 6
	}
	if len(opt.Roots) > 0 {
		Fingerprints(store, opt.Roots, opt.Progress)
	}
	var units []unit
	labels := map[string]string{}
	lists := map[string][]catalog.Entry{}
	for _, d := range store.Drives() {
		labels[d.ID] = d.Label
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		lists[d.ID] = es
		// RAW+JPEG pairs share the base name in one folder.
		byBase := map[string][]int{}
		for i, e := range es {
			if !e.IsDir && media.IsPhoto(e.Ext()) {
				byBase[base(e.Path)] = append(byBase[base(e.Path)], i)
			}
		}
		for _, idxs := range byBase {
			main, pair := -1, -1
			for _, i := range idxs {
				if isJPEG(es[i].Ext()) && main < 0 {
					main = i
				} else if media.KindOf(es[i].Ext()) == media.KindRaw && pair < 0 {
					pair = i
				}
			}
			if main < 0 {
				main, pair = pair, -1
			}
			if main < 0 {
				main = idxs[0]
			}
			h, ok := media.ParseFingerprint(es[main].PHash)
			if (!ok || !usable(h)) && pair >= 0 {
				h, ok = media.ParseFingerprint(es[pair].PHash)
			}
			if !ok || !usable(h) {
				continue
			}
			u := unit{drive: d.ID, idx: main, hash: h}
			if pair >= 0 {
				u.pair = es[pair].Path
			}
			units = append(units, u)
		}
	}
	// Candidates: with ≤ threshold differing bits out of 64, at least one of
	// (threshold+1) bands is identical.
	bands := opt.Threshold + 1
	if bands > 16 {
		bands = 16
	}
	width := 64 / bands
	parent := make([]int, len(units))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for b := 0; b < bands; b++ {
		shift := uint(b * width)
		mask := uint64(1)<<uint(width) - 1
		buckets := map[uint64][]int{}
		for i, u := range units {
			k := (u.hash >> shift) & mask
			buckets[k] = append(buckets[k], i)
		}
		for _, bs := range buckets {
			if len(bs) > 500 {
				continue // a band shared by too many photos says little
			}
			for i := 0; i < len(bs); i++ {
				for j := i + 1; j < len(bs); j++ {
					if media.Distance(units[bs[i]].hash, units[bs[j]].hash) <= opt.Threshold {
						ri, rj := find(bs[i]), find(bs[j])
						if ri != rj {
							parent[ri] = rj
						}
					}
				}
			}
		}
	}
	members := map[int][]int{}
	for i := range units {
		r := find(i)
		members[r] = append(members[r], i)
	}
	var out []Group
	for _, ms := range members {
		if len(ms) < 2 {
			continue
		}
		g := Group{}
		hasDrive := opt.DriveID == ""
		sort.Slice(ms, func(a, b int) bool {
			ea := lists[units[ms[a]].drive][units[ms[a]].idx]
			eb := lists[units[ms[b]].drive][units[ms[b]].idx]
			if ea.Size != eb.Size {
				return ea.Size > eb.Size // biggest (usually the original) first
			}
			return ea.Path < eb.Path
		})
		first := units[ms[0]]
		firstE := lists[first.drive][first.idx]
		allExact := true
		for _, i := range ms {
			u := units[i]
			e := lists[u.drive][u.idx]
			hasDrive = hasDrive || u.drive == opt.DriveID
			p := Photo{DriveID: u.drive, Label: labels[u.drive], Path: e.Path, Pair: u.pair, Size: e.Size,
				Taken: e.Taken, ModTime: e.ModTime, Online: opt.Roots[u.drive] != "", Thumb: e.Thumb,
				Dist: media.Distance(first.hash, u.hash)}
			// Same size and the same look: an exact copy (the duplicates view
			// covers those); a quick hash, when known, must agree too.
			p.Exact = i != ms[0] && e.Size == firstE.Size && p.Dist == 0 && (e.QuickHash == "" || firstE.QuickHash == "" || e.QuickHash == firstE.QuickHash)
			if i != ms[0] && !p.Exact {
				allExact = false
			}
			g.Photos = append(g.Photos, p)
		}
		if !hasDrive || allExact {
			continue // exact copies only: the duplicates view covers them
		}
		g.Note = note(g)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Photos) != len(out[j].Photos) {
			return len(out[i].Photos) > len(out[j].Photos)
		}
		return out[i].Photos[0].Path < out[j].Photos[0].Path
	})
	return out, nil
}

func note(g Group) string {
	sizes := map[int64]bool{}
	maxDist := 0
	for _, p := range g.Photos {
		sizes[p.Size] = true
		if p.Dist > maxDist {
			maxDist = p.Dist
		}
	}
	switch {
	case maxDist == 0:
		return "the same picture saved as different files (resized or re-exported)"
	case maxDist <= 3:
		return "nearly identical: resized, re-compressed or lightly edited"
	}
	return "very similar: edits, crops or shots taken a moment apart"
}

// PairFolder summarises RAW+JPEG pairs in one folder.
type PairFolder struct {
	DriveID  string   `json:"drive"`
	Label    string   `json:"label"`
	Folder   string   `json:"folder"`
	Pairs    int      `json:"pairs"`
	LoneRaw  []string `json:"loneRaw,omitempty"`  // RAWs without their JPEG
	LoneJPEG []string `json:"loneJpeg,omitempty"` // JPEGs without their RAW
}

// Pairs lists folders that hold RAW+JPEG pairs, with the files that lost
// their partner (often a JPEG deleted while culling, or a RAW not copied).
func Pairs(store *catalog.Store, driveID string) ([]PairFolder, error) {
	var out []PairFolder
	for _, d := range store.Drives() {
		if driveID != "" && d.ID != driveID {
			continue
		}
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		type pf struct{ raw, jpg map[string]string }
		dirs := map[string]*pf{}
		for _, e := range es {
			if e.IsDir {
				continue
			}
			ext := e.Ext()
			isRaw := media.KindOf(ext) == media.KindRaw
			if !isRaw && !isJPEG(ext) {
				continue
			}
			f := dirs[e.Dir()]
			if f == nil {
				f = &pf{map[string]string{}, map[string]string{}}
				dirs[e.Dir()] = f
			}
			if isRaw {
				f.raw[base(e.Name())] = e.Path
			} else {
				f.jpg[base(e.Name())] = e.Path
			}
		}
		for dir, f := range dirs {
			r := PairFolder{DriveID: d.ID, Label: d.Label, Folder: dir}
			for b, p := range f.raw {
				if _, ok := f.jpg[b]; ok {
					r.Pairs++
				} else {
					r.LoneRaw = append(r.LoneRaw, p)
				}
			}
			if r.Pairs == 0 {
				continue // a RAW-only or JPEG-only folder is fine
			}
			for b, p := range f.jpg {
				if _, ok := f.raw[b]; !ok {
					r.LoneJPEG = append(r.LoneJPEG, p)
				}
			}
			sort.Strings(r.LoneRaw)
			sort.Strings(r.LoneJPEG)
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := len(out[i].LoneRaw)+len(out[i].LoneJPEG), len(out[j].LoneRaw)+len(out[j].LoneJPEG)
		if li != lj {
			return li > lj
		}
		return out[i].Folder < out[j].Folder
	})
	return out, nil
}
