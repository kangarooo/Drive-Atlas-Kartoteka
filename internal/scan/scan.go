// Package scan walks a drive (or a folder on it) and records every file and
// folder in the catalog, together with photo metadata and preview thumbnails.
package scan

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/btime"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/cull"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/dupes"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/folderstore"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// ThumbMode selects how many thumbnails are stored.
type ThumbMode string

const (
	ThumbsNone  ThumbMode = "none"  // file list only
	ThumbsCover ThumbMode = "cover" // one cover picture per folder (default, a few MB)
	ThumbsAll   ThumbMode = "all"   // a small thumbnail for every photo (~15 KB each)
	ThumbsLarge ThumbMode = "large" // a large preview for every photo (1024 px, ~100 KB each) to view photos while unplugged
)

// Options control a scan.
type Options struct {
	Thumbs     ThumbMode
	ThumbSize  int  // long side in pixels (default 256)
	NoExif     bool // skip reading photo metadata
	SkipHidden bool // skip dot-files and hidden folders
	// Hash precomputes content hashes so duplicates can be found later even
	// while the drive is unplugged: "none" (default), "quick" or "full".
	Hash string
	// Progress is called now and then from the scanning goroutine.
	Progress func(p Progress)
}

// Progress reports scan progress.
type Progress struct {
	Phase  string // "walk" or "thumbs"
	Files  int64
	Bytes  int64
	Thumbs int64
	Total  int64 // thumbs to make (thumbs phase)
	Path   string
}

// Result summarises a finished scan.
type Result struct {
	Files, Dirs int
	Bytes       int64
	Thumbs      int
	Errors      int
	FirstErrors []string
	Duration    time.Duration
	Root        string
	Changed     []folderstore.Conflict // files changed by another program since their folder store was written
}

// Names that are never catalogued (OS bookkeeping, trash, our own marker).
var skipNames = map[string]bool{
	drives.MarkerName: true, drives.LegacyMarkerName: true, "$RECYCLE.BIN": true, "System Volume Information": true,
	".Trashes": true, ".Spotlight-V100": true, ".fseventsd": true, ".TemporaryItems": true,
	".DocumentRevisions-V100": true, "lost+found": true, ".DS_Store": true, "Thumbs.db": true,
	"desktop.ini": true, "$Extend": true, "pagefile.sys": true, "hiberfil.sys": true, "swapfile.sys": true,
	".AppleDouble": true, ".apdisk": true,
}

func skipName(name string) bool {
	if skipNames[name] {
		return true
	}
	return strings.HasPrefix(name, ".Trash-") || strings.HasPrefix(name, "._")
}

// Drive scans a catalogued drive that is mounted at mount. sub limits the
// scan to a sub-folder (slash-separated, relative to the mount; "" = all).
func Drive(store *catalog.Store, d catalog.Drive, mount, sub string, opt Options) (Result, error) {
	prevMode := d.ThumbMode
	if opt.Thumbs == "" {
		opt.Thumbs = ThumbMode(d.ThumbMode) // keep what the drive was added with
	}
	if opt.Thumbs == "" {
		opt.Thumbs = ThumbsCover
	}
	d.ThumbMode = string(opt.Thumbs)
	if opt.Thumbs == ThumbsLarge {
		opt.Thumbs = ThumbsAll
		if opt.ThumbSize <= 0 {
			opt.ThumbSize = 1024
		}
	}
	if opt.ThumbSize <= 0 {
		opt.ThumbSize = 256
	}
	// Preview size changed (e.g. small → large): make them all again.
	regen := prevMode != "" && prevMode != d.ThumbMode && opt.Thumbs != ThumbsNone
	sub = strings.Trim(filepath.ToSlash(sub), "/")
	root := filepath.Join(mount, filepath.FromSlash(sub))
	st, err := os.Stat(root)
	if err != nil {
		return Result{}, err
	}
	if !st.IsDir() {
		return Result{}, errors.New(root + " is not a folder")
	}
	start := time.Now()
	res := Result{Root: root}

	old, _ := store.Entries(d.ID)
	prev := make(map[string]catalog.Entry, len(old))
	for _, e := range old {
		prev[e.Path] = e
	}
	// When re-scanning with a different scan root, keep nothing stale.
	if d.ScanRoot != sub {
		prev = map[string]catalog.Entry{}
	}

	rootDev, haveDev := deviceID(st)
	// Never catalogue the catalog itself (it lives in the home folder).
	ownDir := ""
	if store.Home != "" {
		if r, err := filepath.EvalSymlinks(store.Home); err == nil {
			ownDir = filepath.Clean(r)
		} else {
			ownDir = filepath.Clean(store.Home)
		}
	}
	var entries []catalog.Entry
	photosByDir := map[string][]int{} // dir -> indices into entries
	var files, bytes int64
	lastReport := time.Now()

	walkErr := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			res.Errors++
			if len(res.FirstErrors) < 10 {
				res.FirstErrors = append(res.FirstErrors, err.Error())
			}
			if de != nil && de.IsDir() && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		name := de.Name()
		if skipName(name) || (opt.SkipHidden && strings.HasPrefix(name, ".")) {
			if de.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if de.Type()&fs.ModeSymlink != 0 {
			return nil // don't follow links: they may point off the drive
		}
		if de.IsDir() && ownDir != "" && filepath.Clean(p) == ownDir {
			return fs.SkipDir
		}
		info, err := de.Info()
		if err != nil {
			res.Errors++
			return nil
		}
		if de.IsDir() && haveDev {
			if dev, ok := deviceID(info); ok && dev != rootDev {
				return fs.SkipDir // another file system mounted inside this one
			}
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		e := catalog.Entry{Path: rel, ModTime: info.ModTime().Unix()}
		if bt, ok := btime.Get(p, info); ok {
			e.Created = bt.Unix()
		}
		if de.IsDir() {
			e.IsDir = true
			res.Dirs++
			entries = append(entries, e)
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		e.Size = info.Size()
		// Keep hashes and metadata from the previous scan if the file is unchanged.
		if pe, ok := prev[rel]; ok && pe.Size == e.Size && pe.ModTime == e.ModTime {
			e.QuickHash, e.Hash, e.Taken, e.Camera, e.Thumb, e.PHash, e.Tags = pe.QuickHash, pe.Hash, pe.Taken, pe.Camera, pe.Thumb, pe.PHash, pe.Tags
		}
		if pe, ok := prev[rel]; ok && pe.XMPPending {
			e.Rating, e.Label, e.XMPPending = pe.Rating, pe.Label, true // not written to the sidecar yet
		}
		if (opt.Hash == "quick" || opt.Hash == "full") && e.QuickHash == "" && e.Size > 0 {
			if h, err := dupes.QuickHash(p, e.Size); err == nil {
				e.QuickHash = h
			}
		}
		if opt.Hash == "full" && e.Hash == "" && e.Size > 0 {
			if h, err := dupes.FullHash(p); err == nil {
				e.Hash = h
			}
		}
		ext := e.Ext()
		if media.IsPhoto(ext) {
			if !opt.NoExif && e.Taken == 0 && e.Camera == "" {
				if m, err := media.ReadMeta(p); err == nil {
					if !m.Taken.IsZero() {
						e.Taken = m.Taken.Unix()
					}
					e.Camera = m.Camera()
				}
			}
			if media.Decodable(ext) {
				dir := e.Dir()
				photosByDir[dir] = append(photosByDir[dir], len(entries))
			}
		}
		entries = append(entries, e)
		files++
		bytes += e.Size
		res.Files++
		res.Bytes += e.Size
		if opt.Progress != nil && time.Since(lastReport) > 150*time.Millisecond {
			lastReport = time.Now()
			opt.Progress(Progress{Phase: "walk", Files: files, Bytes: bytes, Path: rel})
		}
		return nil
	})
	if walkErr != nil {
		return res, walkErr
	}
	// Ratings, labels and keywords from XMP sidecars (Lightroom & co) and
	// from folder stores that travelled with their folders.
	cull.ReadSidecars(root, entries)
	res.Changed = folderstore.Import(root, entries)

	// Thumbnails.
	if opt.Thumbs != ThumbsNone {
		if regen {
			for i := range entries {
				entries[i].Thumb = false
			}
			_ = os.RemoveAll(filepath.Join(store.Home, "thumbs", d.ID))
		}
		res.Thumbs = makeThumbs(store, d.ID, root, entries, photosByDir, opt)
	}

	// Folder store files were read above; they aren't shown as files.
	kept := entries[:0]
	for _, e := range entries {
		if e.IsDir || !folderstore.IsStore(e.Name()) {
			kept = append(kept, e)
		}
	}
	entries = kept
	if err := store.SaveEntries(d.ID, entries); err != nil {
		return res, err
	}
	var fileCount int
	var total uint64
	for _, e := range entries {
		if !e.IsDir {
			fileCount++
			total += uint64(e.Size)
		}
	}
	err = store.UpdateDrive(d.ID, func(dd *catalog.Drive) {
		dd.LastScan = time.Now()
		dd.LastSeen = time.Now()
		dd.FileCount = fileCount
		dd.TotalBytes = total
		dd.ScanRoot = sub
		dd.ThumbMode = d.ThumbMode
	})
	res.Duration = time.Since(start)
	return res, err
}

type thumbJob struct {
	idx  int    // entry index, -1 for a folder cover
	dir  string // folder (for covers)
	dest string
}

func makeThumbs(store *catalog.Store, driveID, root string, entries []catalog.Entry,
	photosByDir map[string][]int, opt Options) int {
	var jobs []thumbJob
	dirs := make([]string, 0, len(photosByDir))
	for d := range photosByDir {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		idxs := photosByDir[dir]
		sort.Slice(idxs, func(a, b int) bool { return entries[idxs[a]].Path < entries[idxs[b]].Path })
		// Folder cover: a picture from the middle of the folder. The first frame
		// of a shoot is often a test shot or a grey card.
		cover := idxs[len(idxs)/2]
		dest := store.FolderCoverPath(driveID, dir)
		if !catalog.HasThumb(dest) {
			jobs = append(jobs, thumbJob{idx: cover, dir: dir, dest: dest})
		}
		if opt.Thumbs == ThumbsAll {
			for _, i := range idxs {
				dest := store.ThumbPath(driveID, entries[i].Path)
				if entries[i].Thumb && catalog.HasThumb(dest) {
					continue
				}
				jobs = append(jobs, thumbJob{idx: i, dest: dest})
			}
		}
	}
	if len(jobs) == 0 {
		return 0
	}
	if err := os.MkdirAll(filepath.Dir(store.ThumbPath(driveID, "x")), 0o755); err != nil {
		return 0
	}
	var done int64
	var made int64
	var mu sync.Mutex
	ch := make(chan thumbJob)
	var wg sync.WaitGroup
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				e := entries[j.idx]
				src := filepath.Join(root, filepath.FromSlash(e.Path))
				data, _, ph, tags, err := media.ThumbnailInfo(src, e.Ext(), opt.ThumbSize)
				if err == nil {
					mu.Lock()
					entries[j.idx].PHash = media.FormatFingerprint(ph)
					entries[j.idx].Tags = media.MergeTags(strings.Fields(entries[j.idx].Tags), tags)
					mu.Unlock()
					if os.WriteFile(j.dest, data, 0o644) == nil {
						atomic.AddInt64(&made, 1)
						if j.dir == "" { // per-file thumbnail (covers are tracked by file)
							mu.Lock()
							entries[j.idx].Thumb = true
							mu.Unlock()
						}
					}
				}
				n := atomic.AddInt64(&done, 1)
				if opt.Progress != nil && n%10 == 0 {
					opt.Progress(Progress{Phase: "thumbs", Thumbs: n, Total: int64(len(jobs)), Path: path.Base(e.Path)})
				}
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	return int(made)
}
