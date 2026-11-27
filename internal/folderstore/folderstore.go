// Package folderstore keeps a small hidden file, .drive-atlas.json, in a
// folder: the ratings, labels and photo words of its files, keyed by file
// name. Because it lives inside the folder, the information travels with it
// – moved, renamed, copied to another drive or opened on another computer,
// the folder keeps it. The store also remembers each file's size and date,
// so a file changed by another program since is noticed.
//
// Stores are written only when asked (drive-atlas folder-store write); scans read
// them.
package folderstore

import (
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// Name of the store file in each folder.
const Name = ".drive-atlas.json"

// LegacyName is the store's name before 1.4 (".kartoteka.json"). Scans
// still read it and rename it to Name.
const LegacyName = ".kartoteka.json"

// IsStore reports whether a file name is a folder store (new or old name).
func IsStore(name string) bool { return name == Name || name == LegacyName }

// File is what the store keeps for one file.
type File struct {
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	Rating  int    `json:"rating,omitempty"`
	Label   string `json:"label,omitempty"`
	Tags    string `json:"tags,omitempty"`
}

// Store is the content of a .drive-atlas.json file.
type Store struct {
	Tool    string          `json:"tool"`
	Version int             `json:"version"`
	Written time.Time       `json:"written"`
	Files   map[string]File `json:"files"` // by file name
}

// Result of writing stores.
type Result struct {
	Folders int `json:"folders"`
	Files   int `json:"files"`
}

// Write writes a store into folder (and its sub-folders with recursive) for
// the files that have something worth keeping: a rating, label or words.
// Folders with nothing to keep get no store (an old one is left alone).
func Write(store *catalog.Store, driveID, root, folder string, recursive bool) (Result, error) {
	es, err := store.Entries(driveID)
	if err != nil {
		return Result{}, err
	}
	folder = strings.Trim(folder, "/")
	byDir := map[string]map[string]File{}
	for _, e := range es {
		if e.IsDir || IsStore(e.Name()) {
			continue
		}
		dir := e.Dir()
		if recursive {
			if folder != "" && dir != folder && !strings.HasPrefix(dir, folder+"/") {
				continue
			}
		} else if dir != folder {
			continue
		}
		tags := strings.TrimSpace(strings.ReplaceAll(" "+e.Tags+" ", " ~ai ", " "))
		if e.Rating == 0 && e.Label == "" && tags == "" {
			continue
		}
		if byDir[dir] == nil {
			byDir[dir] = map[string]File{}
		}
		byDir[dir][e.Name()] = File{Size: e.Size, ModTime: e.ModTime, Rating: e.Rating, Label: e.Label, Tags: tags}
	}
	var res Result
	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		s := Store{Tool: "Drive Atlas", Version: 1, Written: time.Now(), Files: byDir[dir]}
		b, err := json.MarshalIndent(s, "", " ")
		if err != nil {
			return res, err
		}
		p := filepath.Join(root, filepath.FromSlash(dir), Name)
		tmp := p + ".drive-atlas-part"
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			return res, err
		}
		if err := os.Rename(tmp, p); err != nil {
			os.Remove(tmp)
			return res, err
		}
		hide(p)
		_ = os.Remove(filepath.Join(filepath.Dir(p), LegacyName)) // the old name, from before 1.4
		res.Folders++
		res.Files += len(s.Files)
	}
	if res.Folders == 0 {
		return res, errors.New("nothing to keep there yet: rate, label or describe some photos first")
	}
	return res, nil
}

// Conflict is a file that changed since its folder store was written.
type Conflict struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Import reads the stores found among a drive's entries (while scanning):
// files without a rating, label or words of their own get them from the
// store. Files whose size or date differ from the store are reported – most
// likely another program edited them.
func Import(root string, entries []catalog.Entry) []Conflict {
	stores := map[string]Store{}
	for _, e := range entries {
		if e.IsDir || !IsStore(e.Name()) {
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(e.Path))
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if e.Name() == LegacyName {
			newP := filepath.Join(filepath.Dir(p), Name)
			if _, err := os.Stat(newP); os.IsNotExist(err) {
				_ = os.Rename(p, newP)
			}
		}
		var s Store
		if json.Unmarshal(b, &s) == nil && s.Files != nil {
			stores[e.Dir()] = s
		}
	}
	if len(stores) == 0 {
		return nil
	}
	var out []Conflict
	present := map[string]bool{}
	for i := range entries {
		e := &entries[i]
		if e.IsDir {
			continue
		}
		s, ok := stores[e.Dir()]
		if !ok {
			continue
		}
		f, ok := s.Files[e.Name()]
		if !ok {
			continue
		}
		present[e.Path] = true
		if f.Size != e.Size || abs(f.ModTime-e.ModTime) > 2 {
			when := time.Unix(e.ModTime, 0).Format("2006-01-02 15:04")
			out = append(out, Conflict{Path: e.Path, Reason: "changed by another program (" + when + ") since its folder store was written"})
		}
		if e.Rating == 0 && f.Rating != 0 && !e.XMPPending {
			e.Rating = f.Rating
		}
		if e.Label == "" && f.Label != "" && !e.XMPPending {
			e.Label = f.Label
		}
		if f.Tags != "" && media.IsPhoto(e.Ext()) {
			e.Tags = media.MergeTags(strings.Fields(e.Tags), strings.Fields(f.Tags))
		}
	}
	for dir, s := range stores {
		for name := range s.Files {
			p := path.Join(dir, name)
			if dir == "" {
				p = name
			}
			if !present[p] {
				out = append(out, Conflict{Path: p, Reason: "in the folder store, but the file is gone (deleted or renamed by another program)"})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func abs(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}
