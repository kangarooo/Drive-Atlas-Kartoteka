// Package catalog stores what Drive Atlas knows about every drive and the
// files on it, so drives stay browsable and searchable after they are
// unplugged.
//
// Layout on disk (inside the catalog home directory):
//
//	drives.json              list of known drives (labels, identity, stats)
//	files/<driveID>.jsonl.gz one JSON line per file or folder on that drive
//	thumbs/<driveID>/<key>.jpg  small preview images (folder covers etc.)
//	journal.jsonl            append-only log of file operations (for undo)
package catalog

import (
	"bufio"
	"compress/gzip"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Drive is one storage volume Drive Atlas has catalogued.
type Drive struct {
	ID         string    `json:"id"`                   // stable ID (from the .drive-atlas-id marker or generated)
	Label      string    `json:"label"`                // user-facing name, e.g. "Weddings 2024 – SSD #3"
	Location   string    `json:"location,omitempty"`   // where the drive physically lives, e.g. "shelf B"
	Notes      string    `json:"notes,omitempty"`      // free text
	Color      string    `json:"color,omitempty"`      // optional colour tag
	Role       string    `json:"role,omitempty"`       // "", "backup", "archive", "working", "system"
	VolumeName string    `json:"volumeName,omitempty"` // OS volume label at last sight
	FSType     string    `json:"fsType,omitempty"`     // file system (ext4, ntfs, apfs, exfat…)
	UUID       string    `json:"uuid,omitempty"`       // volume UUID / serial reported by the OS
	HardwareID string    `json:"hardwareId,omitempty"` // disk model/serial when available
	Capacity   uint64    `json:"capacity,omitempty"`   // bytes
	HasMarker  bool      `json:"hasMarker"`            // true if a .drive-atlas-id file exists on the drive
	LastMount  string    `json:"lastMount,omitempty"`  // mount point / drive letter at last sight
	LastSeen   time.Time `json:"lastSeen"`             // last time the drive was connected
	LastScan   time.Time `json:"lastScan,omitempty"`   // last full scan
	FileCount  int       `json:"fileCount"`            // files (not folders) in catalog
	TotalBytes uint64    `json:"totalBytes"`           // sum of file sizes in catalog
	ScanRoot   string    `json:"scanRoot,omitempty"`   // sub-folder that was scanned ("" = whole drive)
	FreeBytes  uint64    `json:"freeBytes,omitempty"`  // free space at last sight
	ThumbMode  string    `json:"thumbMode,omitempty"`  // previews kept: none, cover, all, large
	NoAutoSync bool      `json:"noAutoSync,omitempty"` // don't rescan automatically when connected
	// Folder is set for a folder on this computer's own disk (the home folder
	// or a folder inside it) catalogued on its own: the absolute path of the
	// folder, which then acts as the "drive root". Nothing is written there.
	Folder string `json:"folder,omitempty"`
	// Host is the computer a Folder entry belongs to; elsewhere it is offline.
	Host      string    `json:"host,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Entry is one file or folder on a drive. Paths are always slash-separated
// and relative to the drive root (or scan root), e.g. "DCIM/100CANON/IMG_0001.JPG".
type Entry struct {
	Path      string `json:"p"`
	Size      int64  `json:"s,omitempty"`
	ModTime   int64  `json:"m,omitempty"`  // modified, unix seconds
	Created   int64  `json:"cr,omitempty"` // created (birth time), unix seconds; 0 where the file system doesn't record it
	IsDir     bool   `json:"d,omitempty"`
	QuickHash string `json:"q,omitempty"`  // hash of size + first/last 64 KiB
	Hash      string `json:"h,omitempty"`  // full-content SHA-256 hash
	Taken     int64  `json:"t,omitempty"`  // photo capture time (EXIF), unix seconds
	Camera    string `json:"c,omitempty"`  // camera model (EXIF)
	Thumb     bool   `json:"th,omitempty"` // a thumbnail exists for this entry
	PHash     string `json:"ph,omitempty"` // visual fingerprint of a photo (16 hex digits), for near-duplicates
	Tags      string `json:"tg,omitempty"` // what the picture shows, space-separated English words ("sunset sea dog")
	Rating    int    `json:"rt,omitempty"` // 1–5 stars, -1 rejected (from or for the XMP sidecar)
	Label     string `json:"lb,omitempty"` // colour label: Red, Yellow, Green, Blue, Purple
	// XMPPending: rated while the drive was unplugged; the sidecar is written
	// when it is connected again.
	XMPPending bool `json:"xp,omitempty"`
}

// Name returns the last path element.
func (e Entry) Name() string { return path.Base(e.Path) }

// Dir returns the parent folder ("" for the root).
func (e Entry) Dir() string {
	d := path.Dir(e.Path)
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// Ext returns the lower-case extension without the dot.
func (e Entry) Ext() string {
	x := strings.ToLower(path.Ext(e.Path))
	return strings.TrimPrefix(x, ".")
}

// Store is the on-disk catalog.
type Store struct {
	Home string

	mu      sync.Mutex
	drives  []*Drive
	entries map[string][]Entry // cache, loaded lazily
}

// DefaultHome returns the catalog directory: $DRIVE_ATLAS_HOME, or the user config
// directory + "/drive-atlas".
func DefaultHome() (string, error) {
	if h := os.Getenv("DRIVE_ATLAS_HOME"); h != "" {
		return h, nil
	}
	if h := os.Getenv("KART_HOME"); h != "" { // name used before 1.4
		return h, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "drive-atlas"), nil
}

// Open opens (creating if needed) the catalog at home.
func Open(home string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(home, "files"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(home, "thumbs"), 0o755); err != nil {
		return nil, err
	}
	s := &Store{Home: home, entries: map[string][]Entry{}}
	if err := s.loadDrives(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) drivesFile() string { return filepath.Join(s.Home, "drives.json") }

func (s *Store) loadDrives() error {
	b, err := os.ReadFile(s.drivesFile())
	if errors.Is(err, os.ErrNotExist) {
		s.drives = nil
		return nil
	}
	if err != nil {
		return err
	}
	var ds []*Drive
	if err := json.Unmarshal(b, &ds); err != nil {
		return fmt.Errorf("catalog: reading %s: %w", s.drivesFile(), err)
	}
	s.drives = ds
	return nil
}

// Reload re-reads drives.json (e.g. after another drive-atlas process changed it).
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadDrives()
}

func (s *Store) saveDrivesLocked() error {
	sort.SliceStable(s.drives, func(i, j int) bool {
		return strings.ToLower(s.drives[i].Label) < strings.ToLower(s.drives[j].Label)
	})
	b, err := json.MarshalIndent(s.drives, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.drivesFile(), b)
}

// Drives returns a copy of all known drives, sorted by label.
func (s *Store) Drives() []Drive {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Drive, 0, len(s.drives))
	for _, d := range s.drives {
		out = append(out, *d)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label)
	})
	return out
}

// Drive looks a drive up by ID.
func (s *Store) Drive(id string) (Drive, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.drives {
		if d.ID == id {
			return *d, true
		}
	}
	return Drive{}, false
}

// FindDrive resolves a user reference: exact ID, ID prefix (≥4 chars),
// exact label (case-insensitive) or unique label prefix.
func (s *Store) FindDrive(ref string) (Drive, error) {
	ds := s.Drives()
	r := strings.ToLower(strings.TrimSpace(ref))
	if r == "" {
		return Drive{}, errors.New("empty drive reference")
	}
	for _, d := range ds {
		if d.ID == ref || strings.ToLower(d.Label) == r {
			return d, nil
		}
	}
	var matches []Drive
	for _, d := range ds {
		if (len(r) >= 4 && strings.HasPrefix(d.ID, r)) || strings.HasPrefix(strings.ToLower(d.Label), r) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Drive{}, fmt.Errorf("no drive matches %q (see `drive-atlas drives`)", ref)
	default:
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.Label
		}
		return Drive{}, fmt.Errorf("%q matches several drives: %s", ref, strings.Join(names, ", "))
	}
}

// PutDrive inserts or updates a drive.
func (s *Store) PutDrive(d Drive) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	for i, old := range s.drives {
		if old.ID == d.ID {
			cp := d
			s.drives[i] = &cp
			return s.saveDrivesLocked()
		}
	}
	cp := d
	s.drives = append(s.drives, &cp)
	return s.saveDrivesLocked()
}

// UpdateDrive applies fn to the stored drive with the given ID and saves.
func (s *Store) UpdateDrive(id string, fn func(*Drive)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.drives {
		if d.ID == id {
			fn(d)
			return s.saveDrivesLocked()
		}
	}
	return fmt.Errorf("unknown drive %s", id)
}

// RemoveDrive forgets a drive and deletes its file list and thumbnails
// from the catalog. Nothing on the drive itself is touched.
func (s *Store) RemoveDrive(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.drives[:0]
	found := false
	for _, d := range s.drives {
		if d.ID == id {
			found = true
			continue
		}
		kept = append(kept, d)
	}
	if !found {
		return fmt.Errorf("unknown drive %s", id)
	}
	s.drives = kept
	delete(s.entries, id)
	_ = os.Remove(s.entriesFile(id))
	_ = os.RemoveAll(filepath.Join(s.Home, "thumbs", id))
	return s.saveDrivesLocked()
}

func (s *Store) entriesFile(id string) string {
	return filepath.Join(s.Home, "files", id+".jsonl.gz")
}

// Entries returns all entries of a drive (cached after the first load).
// The returned slice must not be modified.
func (s *Store) Entries(id string) ([]Entry, error) {
	s.mu.Lock()
	if e, ok := s.entries[id]; ok {
		s.mu.Unlock()
		return e, nil
	}
	s.mu.Unlock()

	f, err := os.Open(s.entriesFile(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	var out []Entry
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("catalog: corrupt line in %s: %w", s.entriesFile(id), err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.entries[id] = out
	s.mu.Unlock()
	return out, nil
}

// SaveEntries replaces the file list of a drive.
func (s *Store) SaveEntries(id string, entries []Entry) error {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	tmp := s.entriesFile(id) + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	bw := bufio.NewWriter(gz)
	enc := json.NewEncoder(bw)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := gz.Close(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, s.entriesFile(id)); err != nil {
		return err
	}
	s.mu.Lock()
	s.entries[id] = entries
	s.mu.Unlock()
	return nil
}

// ThumbPath returns where the thumbnail for a path on a drive is stored.
func (s *Store) ThumbPath(driveID, relPath string) string {
	sum := sha1.Sum([]byte(relPath))
	return filepath.Join(s.Home, "thumbs", driveID, hex.EncodeToString(sum[:8])+".jpg")
}

// FolderCoverPath returns where the cover thumbnail of a folder is stored.
func (s *Store) FolderCoverPath(driveID, dir string) string {
	return s.ThumbPath(driveID, "folder:"+dir)
}

// HasThumb reports whether a thumbnail file exists.
func HasThumb(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

// JournalRecord is one logged file operation.
type JournalRecord struct {
	Time  time.Time `json:"time"`
	Op    string    `json:"op"` // "move", "rename", "trash", "mkdir"
	Drive string    `json:"drive,omitempty"`
	From  string    `json:"from,omitempty"`
	To    string    `json:"to,omitempty"`
	Batch string    `json:"batch,omitempty"`
}

// AppendJournal appends records to the undo journal.
func (s *Store) AppendJournal(recs ...JournalRecord) error {
	f, err := os.OpenFile(filepath.Join(s.Home, "journal.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, r := range recs {
		if r.Time.IsZero() {
			r.Time = time.Now()
		}
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return nil
}

func writeFileAtomic(name string, data []byte) error {
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// Favorite is a bookmarked file or folder.
type Favorite struct {
	DriveID string    `json:"driveId"`
	Path    string    `json:"path"`
	Note    string    `json:"note,omitempty"`
	Added   time.Time `json:"added"`
}

func (s *Store) favoritesFile() string { return filepath.Join(s.Home, "favorites.json") }

// Favorites returns all bookmarks, newest first.
func (s *Store) Favorites() []Favorite {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.favoritesLocked()
}

func (s *Store) favoritesLocked() []Favorite {
	b, err := os.ReadFile(s.favoritesFile())
	if err != nil {
		return nil
	}
	var fs []Favorite
	_ = json.Unmarshal(b, &fs)
	sort.SliceStable(fs, func(i, j int) bool { return fs[i].Added.After(fs[j].Added) })
	return fs
}

// IsFavorite reports whether a path on a drive is bookmarked.
func (s *Store) IsFavorite(driveID, p string) bool {
	for _, f := range s.Favorites() {
		if f.DriveID == driveID && f.Path == p {
			return true
		}
	}
	return false
}

// SetFavorite adds (on) or removes a bookmark.
func (s *Store) SetFavorite(driveID, p, note string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fs := s.favoritesLocked()
	kept := make([]Favorite, 0, len(fs)+1)
	for _, f := range fs {
		if f.DriveID == driveID && f.Path == p {
			continue
		}
		kept = append(kept, f)
	}
	if on {
		kept = append(kept, Favorite{DriveID: driveID, Path: p, Note: note, Added: time.Now()})
	}
	b, err := json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.favoritesFile(), b)
}
