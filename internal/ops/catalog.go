package ops

import (
	"os"
	"path"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// editor keeps the catalog's file lists in step with applied changes, so the
// drives don't have to be scanned again.
type editor struct {
	store   *catalog.Store
	entries map[string][]catalog.Entry // drive -> working copy
	dirty   map[string]bool
}

func newEditor(store *catalog.Store) *editor {
	return &editor{store: store, entries: map[string][]catalog.Entry{}, dirty: map[string]bool{}}
}

func (e *editor) list(drive string) []catalog.Entry {
	if es, ok := e.entries[drive]; ok {
		return es
	}
	src, _ := e.store.Entries(drive)
	es := append([]catalog.Entry(nil), src...)
	e.entries[drive] = es
	return es
}

func (e *editor) set(drive string, es []catalog.Entry) {
	e.entries[drive] = es
	e.dirty[drive] = true
}

func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// ensureDirs adds catalog folder entries for dir and its parents.
func (e *editor) ensureDirs(drive, dir string) {
	if dir == "" || dir == "." {
		return
	}
	es := e.list(drive)
	have := map[string]bool{}
	for _, x := range es {
		if x.IsDir {
			have[x.Path] = true
		}
	}
	now := time.Now().Unix()
	for d := dir; d != "" && d != "."; d = path.Dir(d) {
		if !have[d] {
			es = append(es, catalog.Entry{Path: d, IsDir: true, ModTime: now})
		}
		if path.Dir(d) == d {
			break
		}
	}
	e.set(drive, es)
}

func (e *editor) apply(s Step, reverse bool) {
	from, to := s.From, s.To
	if reverse {
		from, to = to, from
	}
	switch s.Op {
	case OpMkdir, OpRmdir:
		dir := folderOf(s)
		create := (s.Op == OpMkdir) != reverse
		if create {
			e.ensureDirs(s.Drive, dir)
			return
		}
		es := e.list(s.Drive)
		out := es[:0]
		for _, x := range es {
			if !(x.IsDir && x.Path == dir) {
				out = append(out, x)
			}
		}
		e.set(s.Drive, out)
	case OpMove:
		es := e.list(s.Drive)
		for i := range es {
			if under(es[i].Path, from) {
				old := es[i].Path
				es[i].Path = to + strings.TrimPrefix(old, from)
				if es[i].Thumb {
					_ = os.Rename(e.store.ThumbPath(s.Drive, old), e.store.ThumbPath(s.Drive, es[i].Path))
				}
				if es[i].IsDir {
					_ = os.Rename(e.store.FolderCoverPath(s.Drive, old), e.store.FolderCoverPath(s.Drive, es[i].Path))
				}
			}
		}
		e.set(s.Drive, es)
		e.ensureDirs(s.Drive, path.Dir(to))
	case OpCopy:
		if reverse {
			es := e.list(s.Target())
			out := es[:0]
			for _, x := range es {
				if x.Path != s.To {
					out = append(out, x)
				}
			}
			e.set(s.Target(), out)
			return
		}
		var src *catalog.Entry
		for _, x := range e.list(s.Drive) {
			if x.Path == s.From {
				x := x
				src = &x
				break
			}
		}
		if src == nil {
			return
		}
		c := *src
		c.Path, c.Thumb = s.To, false
		e.set(s.Target(), append(e.list(s.Target()), c))
		e.ensureDirs(s.Target(), path.Dir(s.To))
	}
}

func (e *editor) save() error {
	for drive := range e.dirty {
		es := e.entries[drive]
		if err := e.store.SaveEntries(drive, es); err != nil {
			return err
		}
		var files int
		var total uint64
		for _, x := range es {
			if !x.IsDir {
				files++
				total += uint64(x.Size)
			}
		}
		_ = e.store.UpdateDrive(drive, func(d *catalog.Drive) { d.FileCount, d.TotalBytes = files, total })
	}
	return nil
}
