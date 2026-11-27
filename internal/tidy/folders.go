// Package tidy suggests ways to clean up folder structures:
//
//   - Folders that are copies of each other, wholly or partly, on the same
//     drive or on different drives, with the best folder to keep as the home
//     and a merge plan that brings the missing files there.
//   - Folders that are nested more than they need to be (a folder holding
//     only one folder, "Shoot/Shoot" after unzipping), with a flatten plan.
//
// Nothing here changes files: it returns suggestions and ops.Plans, which
// are applied (dry run first, with undo) by the ops package.
package tidy

import (
	"path"
	"sort"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Relations between two folders.
const (
	Identical   = "identical"   // the same files
	Subset      = "subset"      // every file of A is also in B
	Overlapping = "overlapping" // many files in common, each has its own
	Diverged    = "diverged"    // same file names, but changed content
)

// FolderRef names a folder on a drive.
type FolderRef struct {
	DriveID string `json:"drive"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
	Newest  int64  `json:"newest"` // newest file modification time
	Online  bool   `json:"online"`
	Role    string `json:"role,omitempty"`
}

// Match is a pair of related folders.
type Match struct {
	A        FolderRef `json:"a"`
	B        FolderRef `json:"b"`
	Relation string    `json:"relation"`
	Common   int       `json:"common"`  // files with the same name and content
	OnlyA    int       `json:"onlyA"`   // files only in A
	OnlyB    int       `json:"onlyB"`   // files only in B
	Changed  int       `json:"changed"` // same name, different content
	Keep     string    `json:"keep"`    // "a" or "b": suggested home folder
	Reason   string    `json:"reason"`  // why that one
	Wasted   int64     `json:"wasted"`  // bytes held twice
	Summary  string    `json:"summary"` // one line
}

// CompareOptions control folder comparison.
type CompareOptions struct {
	Online   map[string]bool
	MinFiles int     // ignore folders with fewer files (default 3)
	MinShare float64 // overlapping: share of the smaller folder in common (default 0.5)
	DriveID  string  // only pairs involving this drive
}

type fileKey struct {
	name string
	size int64
}

type folderInfo struct {
	ref   FolderRef
	files map[string]catalog.Entry // relative path inside the folder -> entry
}

const maxCopies = 8 // keys found in more folders are too common to tell anything

// Compare finds related folders across all drives.
func Compare(store *catalog.Store, opt CompareOptions) ([]Match, error) {
	if opt.MinFiles <= 0 {
		opt.MinFiles = 3
	}
	if opt.MinShare <= 0 {
		opt.MinShare = 0.5
	}
	folders := map[string]*folderInfo{} // "drive\x00path"
	keyIndex := map[fileKey][]string{}
	for _, d := range store.Drives() {
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if e.IsDir || e.Size < 1024 || skipFile(e.Name()) {
				continue
			}
			// The file belongs to every folder above it (not the drive root).
			for dir := e.Dir(); dir != ""; dir = parent(dir) {
				id := d.ID + "\x00" + dir
				fi := folders[id]
				if fi == nil {
					fi = &folderInfo{ref: FolderRef{DriveID: d.ID, Label: d.Label, Path: dir,
						Online: opt.Online[d.ID], Role: d.Role}, files: map[string]catalog.Entry{}}
					folders[id] = fi
				}
				rel := strings.TrimPrefix(e.Path, dir+"/")
				fi.files[rel] = e
				fi.ref.Files++
				fi.ref.Bytes += e.Size
				if e.ModTime > fi.ref.Newest {
					fi.ref.Newest = e.ModTime
				}
			}
			k := fileKey{strings.ToLower(e.Name()), e.Size}
			if len(keyIndex[k]) <= maxCopies {
				keyIndex[k] = append(keyIndex[k], d.ID+"\x00"+e.Dir())
			}
		}
	}
	// Candidate pairs: folders (and their parents) sharing files.
	pairs := map[[2]string]bool{}
	for _, locs := range keyIndex {
		if len(locs) < 2 || len(locs) > maxCopies {
			continue
		}
		for i := 0; i < len(locs); i++ {
			for j := i + 1; j < len(locs); j++ {
				a, b := locs[i], locs[j]
				for a != "" && b != "" {
					if a != b && !lineage(a, b) {
						p := [2]string{a, b}
						if b < a {
							p = [2]string{b, a}
						}
						pairs[p] = true
					}
					a, b = parentID(a), parentID(b)
				}
			}
		}
	}
	var out []Match
	for p := range pairs {
		fa, fb := folders[p[0]], folders[p[1]]
		if fa == nil || fb == nil || fa.ref.Files < opt.MinFiles || fb.ref.Files < opt.MinFiles {
			continue
		}
		if opt.DriveID != "" && fa.ref.DriveID != opt.DriveID && fb.ref.DriveID != opt.DriveID {
			continue
		}
		if m, ok := compare(fa, fb, opt.MinShare); ok {
			out = append(out, m)
		}
	}
	out = topmost(out)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Wasted != out[j].Wasted {
			return out[i].Wasted > out[j].Wasted
		}
		return out[i].A.Path < out[j].A.Path
	})
	return out, nil
}

func parent(dir string) string {
	p := path.Dir(dir)
	if p == "." || p == "/" {
		return ""
	}
	return p
}

func parentID(id string) string {
	drive, dir, _ := strings.Cut(id, "\x00")
	p := parent(dir)
	if p == "" {
		return ""
	}
	return drive + "\x00" + p
}

// lineage: one folder is inside the other on the same drive.
func lineage(a, b string) bool {
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// Files that say nothing about a folder's content.
func skipFile(name string) bool {
	switch strings.ToLower(name) {
	case "thumbs.db", ".ds_store", "desktop.ini", "folder.jpg", "albumart.jpg", ".picasa.ini", "picasa.ini":
		return true
	}
	return strings.HasPrefix(name, "._")
}

func sameContent(a, b catalog.Entry) bool {
	if a.Size != b.Size {
		return false
	}
	if a.Hash != "" && b.Hash != "" {
		return a.Hash == b.Hash
	}
	if a.QuickHash != "" && b.QuickHash != "" {
		return a.QuickHash == b.QuickHash
	}
	return true // same name and size: very likely the same
}

func compare(fa, fb *folderInfo, minShare float64) (Match, bool) {
	m := Match{A: fa.ref, B: fb.ref}
	// Files are matched by their path inside the folder, falling back to the
	// file name alone so a re-sorted copy still matches.
	byName := map[string][]string{}
	for rel := range fb.files {
		n := strings.ToLower(path.Base(rel))
		byName[n] = append(byName[n], rel)
	}
	used := map[string]bool{}
	var bytesCommon int64
	for rel, ea := range fa.files {
		eb, ok := fb.files[rel]
		if !ok {
			for _, cand := range byName[strings.ToLower(path.Base(rel))] {
				if !used[cand] {
					eb, ok, rel = fb.files[cand], true, cand
					break
				}
			}
		}
		if !ok || used[rel] {
			m.OnlyA++
			continue
		}
		used[rel] = true
		if sameContent(ea, eb) {
			m.Common++
			bytesCommon += ea.Size
		} else {
			m.Changed++
		}
	}
	m.OnlyB = len(fb.files) - len(used)
	small := len(fa.files)
	if len(fb.files) < small {
		small = len(fb.files)
	}
	switch {
	case m.Common+m.Changed == 0:
		return m, false
	case m.Changed > 0 && m.Changed*2 >= m.Common+m.Changed:
		m.Relation = Diverged
	case m.OnlyA == 0 && m.OnlyB == 0 && m.Changed == 0:
		m.Relation = Identical
	case m.Changed == 0 && (m.OnlyA == 0 || m.OnlyB == 0):
		m.Relation = Subset
		if m.OnlyA > 0 { // keep A as the smaller one
			m.A, m.B = m.B, m.A
			m.OnlyA, m.OnlyB = m.OnlyB, m.OnlyA
		}
	case float64(m.Common+m.Changed) >= minShare*float64(small):
		m.Relation = Overlapping
	default:
		return m, false
	}
	m.Wasted = bytesCommon
	m.Keep, m.Reason = bestHome(m)
	m.Summary = summary(m)
	return m, true
}

// bestHome scores which folder should become the one place for these files:
// the more complete one, then the one on a working (not backup) drive, then
// the more recently changed one, then the one that is connected.
func bestHome(m Match) (string, string) {
	score := func(f FolderRef, only int) float64 {
		s := float64(f.Files) + float64(only)*2
		switch f.Role {
		case "backup":
			s -= 1e6
		case "archive":
			s -= 1e3
		case "working":
			s += 1e3
		}
		s += float64(f.Newest) / 1e10
		if f.Online {
			s += 0.5
		}
		return s
	}
	keep, k, other := "a", m.A, m.B
	onlyKeep, onlyOther := m.OnlyA, m.OnlyB
	if score(m.B, m.OnlyB) > score(m.A, m.OnlyA) {
		keep, k, other = "b", m.B, m.A
		onlyKeep, onlyOther = m.OnlyB, m.OnlyA
	}
	switch {
	case other.Role == "backup" && k.Role != "backup":
		return keep, "the other one is on a backup drive"
	case onlyKeep > 0 && onlyOther == 0:
		return keep, "it has every file"
	case k.Files > other.Files:
		return keep, "it has more files"
	case k.Newest > other.Newest:
		return keep, "it was changed more recently"
	case k.Online && !other.Online:
		return keep, "it is connected"
	}
	return keep, "both are equally good"
}

func summary(m Match) string {
	switch m.Relation {
	case Identical:
		return "Same files in both folders"
	case Subset:
		return "Every file of the first is also in the second"
	case Diverged:
		return "Same file names, but many were changed"
	}
	return "Many files in common, each has files of its own"
}

// topmost drops pairs whose parent folders form the same kind of pair, so
// "Shoot ↔ Shoot copy" is reported once rather than once per sub-folder.
func topmost(ms []Match) []Match {
	key := func(a, b FolderRef) string {
		x, y := a.DriveID+"\x00"+a.Path, b.DriveID+"\x00"+b.Path
		if y < x {
			x, y = y, x
		}
		return x + "|" + y
	}
	have := map[string]string{}
	for _, m := range ms {
		have[key(m.A, m.B)] = m.Relation
	}
	var out []Match
	for _, m := range ms {
		pa, pb := m.A, m.B
		pa.Path, pb.Path = parent(m.A.Path), parent(m.B.Path)
		covered := false
		for pa.Path != "" && pb.Path != "" {
			if r, ok := have[key(pa, pb)]; ok && (r == m.Relation || r == Identical) {
				covered = true
				break
			}
			pa.Path, pb.Path = parent(pa.Path), parent(pb.Path)
		}
		if !covered {
			out = append(out, m)
		}
	}
	return out
}
