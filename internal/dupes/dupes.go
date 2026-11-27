// Package dupes finds duplicate files across all catalogued drives —
// including drives that are not connected right now, as long as their files
// were hashed while they were.
//
// Files are compared in stages so that only true candidates are read:
//
//  1. same size
//  2. same quick hash (size + first and last 64 KiB)
//  3. same full SHA-256 hash
//
// Hashes are saved in the catalog, so the next run (and offline drives)
// don't need to read the files again.
package dupes

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Member is one copy of a duplicated file.
type Member struct {
	DriveID string
	Path    string // relative to the drive's scan root
	Online  bool
	ModTime int64
}

// Group is a set of identical files.
type Group struct {
	Size    int64
	Hash    string
	Exact   bool // all members verified with a full hash
	Members []Member
}

// Wasted is the space the extra copies take.
func (g Group) Wasted() int64 { return g.Size * int64(len(g.Members)-1) }

// Options control duplicate search.
type Options struct {
	MinSize int64 // ignore files smaller than this (default 1 byte)
	// Online maps drive IDs to their current mount point; only these drives
	// can be read to compute missing hashes.
	Online map[string]string
	// QuickOnly stops after the quick hash (faster, very rarely wrong).
	QuickOnly bool
	Progress  func(done, total int)
}

type ref struct {
	drive string
	idx   int
}

// Find returns duplicate groups sorted by wasted space (largest first).
func Find(store *catalog.Store, opt Options) ([]Group, error) {
	if opt.MinSize <= 0 {
		opt.MinSize = 1
	}
	all := map[string][]catalog.Entry{}
	roots := map[string]string{}
	for _, d := range store.Drives() {
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		// Work on a copy: we fill in hashes and save them back.
		cp := make([]catalog.Entry, len(es))
		copy(cp, es)
		all[d.ID] = cp
		if mp, ok := opt.Online[d.ID]; ok {
			roots[d.ID] = filepath.Join(mp, filepath.FromSlash(d.ScanRoot))
		}
	}

	bySize := map[int64][]ref{}
	for id, es := range all {
		for i, e := range es {
			if e.IsDir || e.Size < opt.MinSize {
				continue
			}
			bySize[e.Size] = append(bySize[e.Size], ref{id, i})
		}
	}

	// Count work for progress.
	total := 0
	for _, rs := range bySize {
		if len(rs) > 1 {
			total += len(rs)
		}
	}
	done := 0
	changed := map[string]bool{}

	entry := func(r ref) *catalog.Entry { return &all[r.drive][r.idx] }
	absPath := func(r ref) (string, bool) {
		root, ok := roots[r.drive]
		if !ok {
			return "", false
		}
		return filepath.Join(root, filepath.FromSlash(entry(r).Path)), true
	}

	var groups []Group
	for size, rs := range bySize {
		if len(rs) < 2 {
			continue
		}
		// Stage 2: quick hash.
		byQuick := map[string][]ref{}
		for _, r := range rs {
			e := entry(r)
			if e.QuickHash == "" {
				if p, ok := absPath(r); ok {
					if h, err := QuickHash(p, size); err == nil {
						e.QuickHash = h
						changed[r.drive] = true
					}
				}
			}
			done++
			if opt.Progress != nil && done%50 == 0 {
				opt.Progress(done, total)
			}
			if e.QuickHash == "" {
				continue // offline and never hashed: can't compare
			}
			byQuick[e.QuickHash] = append(byQuick[e.QuickHash], r)
		}
		for qh, qrs := range byQuick {
			if len(qrs) < 2 {
				continue
			}
			if opt.QuickOnly {
				groups = append(groups, makeGroup(size, qh, false, qrs, entry, roots))
				continue
			}
			// Stage 3: full hash. Members we can't read keep only the quick hash.
			byFull := map[string][]ref{}
			var unverified []ref
			for _, r := range qrs {
				e := entry(r)
				if e.Hash == "" {
					if p, ok := absPath(r); ok {
						if h, err := FullHash(p); err == nil {
							e.Hash = h
							changed[r.drive] = true
						}
					}
				}
				if e.Hash == "" {
					unverified = append(unverified, r)
					continue
				}
				byFull[e.Hash] = append(byFull[e.Hash], r)
			}
			// Attach unverified (offline) copies to the biggest verified group.
			var bestHash string
			for h, frs := range byFull {
				if len(frs) > len(byFull[bestHash]) {
					bestHash = h
				}
			}
			for h, frs := range byFull {
				members := frs
				exact := true
				if h == bestHash && len(unverified) > 0 {
					members = append(append([]ref(nil), frs...), unverified...)
					exact = false
				}
				if len(members) > 1 {
					groups = append(groups, makeGroup(size, h, exact, members, entry, roots))
				}
			}
			if len(byFull) == 0 && len(unverified) > 1 {
				groups = append(groups, makeGroup(size, qh, false, unverified, entry, roots))
			}
		}
	}
	if opt.Progress != nil {
		opt.Progress(total, total)
	}

	for id := range changed {
		if err := store.SaveEntries(id, all[id]); err != nil {
			return groups, err
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Wasted() != groups[j].Wasted() {
			return groups[i].Wasted() > groups[j].Wasted()
		}
		return groups[i].Members[0].Path < groups[j].Members[0].Path
	})
	return groups, nil
}

func makeGroup(size int64, hash string, exact bool, rs []ref, entry func(ref) *catalog.Entry, roots map[string]string) Group {
	g := Group{Size: size, Hash: hash, Exact: exact}
	for _, r := range rs {
		e := entry(r)
		_, online := roots[r.drive]
		g.Members = append(g.Members, Member{DriveID: r.drive, Path: e.Path, Online: online, ModTime: e.ModTime})
	}
	sort.Slice(g.Members, func(i, j int) bool {
		if g.Members[i].DriveID != g.Members[j].DriveID {
			return g.Members[i].DriveID < g.Members[j].DriveID
		}
		return g.Members[i].Path < g.Members[j].Path
	})
	return g
}

const quickChunk = 64 * 1024

// QuickHash hashes the size and the first and last 64 KiB of a file.
func QuickHash(path string, size int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	var sb [8]byte
	binary.LittleEndian.PutUint64(sb[:], uint64(size))
	h.Write(sb[:])
	buf := make([]byte, quickChunk)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	h.Write(buf[:n])
	if size > 2*quickChunk {
		if _, err := f.ReadAt(buf, size-quickChunk); err != nil && err != io.EOF {
			return "", err
		}
		h.Write(buf)
	} else if size > quickChunk {
		rest, err := io.ReadAll(f)
		if err != nil {
			return "", err
		}
		h.Write(rest)
	}
	return "q" + hex.EncodeToString(h.Sum(nil)[:12]), nil
}

// FullHash returns the SHA-256 of the whole file.
func FullHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, 1<<20)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
