package lrcat

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Folder is a folder a Lightroom catalog manages.
type Folder struct {
	Path string `json:"path"` // absolute, with forward slashes, as Lightroom stores it ("C:/Photos/2024/Smith")
}

// Folders lists the folders a Lightroom catalog manages, as absolute paths.
func Folders(catalogPath string) ([]Folder, error) {
	d, err := openDB(catalogPath)
	if err != nil {
		return nil, err
	}
	roots, err := d.rows("AgLibraryRootFolder")
	if err != nil {
		return nil, err
	}
	rootPath := map[int64]string{}
	for _, r := range roots {
		id, _ := r["id_local"].(int64)
		p, _ := r["absolutePath"].(string)
		rootPath[id] = p
	}
	fs, err := d.rows("AgLibraryFolder")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Folder
	for _, f := range fs {
		root, _ := f["rootFolder"].(int64)
		rel, _ := f["pathFromRoot"].(string)
		base, ok := rootPath[root]
		if !ok {
			continue
		}
		p := strings.TrimRight(strings.ReplaceAll(base+rel, `\`, "/"), "/")
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, Folder{Path: p})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	if len(out) == 0 {
		return nil, fmt.Errorf("%s manages no folders", path.Base(strings.ReplaceAll(catalogPath, `\`, "/")))
	}
	return out, nil
}
