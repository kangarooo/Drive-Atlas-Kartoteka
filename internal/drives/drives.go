// Package drives lists the storage volumes connected to this computer and
// works out which catalogued drive each one is.
//
// Identity works in two layers:
//
//  1. A small hidden marker file (.drive-atlas-id) at the drive root holds a stable
//     random ID. It survives reformat-free relabels, changed drive letters and
//     mount points, and lets clones be detected.
//  2. When the drive can't or shouldn't be written to (camera cards, NTFS on
//     macOS, client drives, read-only media) a fingerprint of OS-reported
//     facts is used instead: volume UUID/serial + capacity + file system.
package drives

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Volume is a mounted file system as reported by the OS.
type Volume struct {
	MountPoint string // "/media/janis/WD", "/Volumes/WD", "E:\"
	Device     string // "/dev/sdb1", "disk4s1", "E:"
	Label      string // volume name
	UUID       string // volume UUID or serial number
	HardwareID string // disk model + serial if known
	FSType     string
	Capacity   uint64
	Free       uint64
	Removable  bool
	System     bool // the OS / boot volume
}

// Display returns a short human description.
func (v Volume) Display() string {
	name := v.Label
	if name == "" {
		name = filepath.Base(strings.TrimRight(v.MountPoint, `/\`))
	}
	if name == "" || name == "." || name == "/" {
		name = v.MountPoint
	}
	return name
}

// List returns the currently mounted volumes worth showing (pseudo file
// systems, snaps, container overlays etc. are filtered out).
func List() ([]Volume, error) {
	vols, err := listVolumes()
	if err != nil {
		return nil, err
	}
	// The computer's own system disk often has no usable UUID inside VMs and
	// containers; tie it to the computer's name instead.
	host, _ := os.Hostname()
	out := vols[:0]
	for _, v := range vols {
		if IsOSPartition(v) {
			continue // boot, EFI, recovery: never shown, never touched
		}
		if v.System && v.HardwareID == "" && host != "" {
			v.HardwareID = "host:" + host
		}
		out = append(out, v)
	}
	return out, nil
}

// IsOSPartition reports partitions that belong to the operating system's
// start-up machinery (boot, EFI, recovery, reserved), which Drive Atlas
// hides completely. Removable drives are never hidden by label alone.
func IsOSPartition(v Volume) bool {
	l := strings.ToLower(v.Label)
	mp := strings.ToLower(filepath.ToSlash(v.MountPoint))
	for _, p := range []string{"/boot", "/efi", "/recovery", "/system/volumes/", "/private/var/vm"} {
		if mp == p || strings.HasPrefix(mp, p+"/") || (strings.HasSuffix(p, "/") && strings.HasPrefix(mp, p)) {
			return true
		}
	}
	if v.Removable {
		return false
	}
	for _, w := range []string{"boot", "efi", "esp", "recovery", "system reserved", "swap", "msr", "winre", "preboot", "vm"} {
		if l == w || strings.HasSuffix(l, "_"+w) || strings.HasSuffix(l, "-"+w) || strings.HasSuffix(l, " "+w) ||
			strings.HasPrefix(l, w+"_") || strings.HasPrefix(l, w+" ") {
			return true
		}
	}
	// Small FAT partitions on an internal disk are EFI/boot partitions.
	fs := strings.ToLower(v.FSType)
	if !v.System && (fs == "vfat" || fs == "fat" || fs == "msdos" || fs == "fat32") && v.Capacity > 0 && v.Capacity < 2<<30 {
		return true
	}
	return false
}

// MarkerName is the file written at the root of catalogued drives.
const MarkerName = ".drive-atlas-id"

// LegacyMarkerName is the marker's name before 1.4 (".kart-id"). A drive
// that still has it is recognised, and the file is renamed to MarkerName.
const LegacyMarkerName = ".kart-id"

// Marker is the content of the .drive-atlas-id file.
type Marker struct {
	ID      string    `json:"id"`
	Label   string    `json:"label,omitempty"`
	Created time.Time `json:"created"`
	Tool    string    `json:"tool"`
}

// ReadMarker reads the .drive-atlas-id marker from a volume root.
func ReadMarker(root string) (Marker, error) {
	p := filepath.Join(root, MarkerName)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		old := filepath.Join(root, LegacyMarkerName)
		if b, err = os.ReadFile(old); err == nil {
			_ = os.Rename(old, p) // switch to the new name where the drive is writable
		}
	}
	if err != nil {
		return Marker{}, err
	}
	var m Marker
	if err := json.Unmarshal(b, &m); err != nil {
		return Marker{}, fmt.Errorf("invalid %s: %w", MarkerName, err)
	}
	if m.ID == "" {
		return Marker{}, fmt.Errorf("invalid %s: missing id", MarkerName)
	}
	return m, nil
}

// WriteMarker writes the marker file and, on Windows, hides it.
func WriteMarker(root string, m Marker) error {
	if m.Tool == "" {
		m.Tool = "Drive Atlas"
	}
	if m.Created.IsZero() {
		m.Created = time.Now()
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(root, MarkerName)
	if err := os.WriteFile(p, append(b, '\n'), 0o644); err != nil {
		return err
	}
	hideFile(p)
	return nil
}

// NewID returns a random 16-hex-character ID.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Match describes how a connected volume relates to the catalog.
type Match struct {
	Volume Volume
	Drive  *catalog.Drive // nil if the volume is not catalogued
	By     string         // "marker", "fingerprint" or ""
	Marker *Marker        // marker found on the volume, if any
	Clone  bool           // marker ID already used by another connected volume
}

// Identify matches connected volumes against the catalog drives.
func Identify(vols []Volume, known []catalog.Drive) []Match {
	byID := map[string]catalog.Drive{}
	var volumeDrives []catalog.Drive
	for _, d := range known {
		if d.Folder != "" {
			continue // folders on a computer's own disk are matched by path
		}
		byID[d.ID] = d
		volumeDrives = append(volumeDrives, d)
	}
	seenMarker := map[string]bool{}
	out := make([]Match, 0, len(vols))
	for _, v := range vols {
		m := Match{Volume: v}
		if mk, err := ReadMarker(v.MountPoint); err == nil {
			mk := mk
			m.Marker = &mk
			if seenMarker[mk.ID] {
				m.Clone = true
			}
			seenMarker[mk.ID] = true
			if d, ok := byID[mk.ID]; ok && !m.Clone {
				d := d
				m.Drive = &d
				m.By = "marker"
			}
		}
		if m.Drive == nil && !m.Clone {
			if d := matchFingerprint(v, volumeDrives); d != nil {
				m.Drive = d
				m.By = "fingerprint"
			}
		}
		out = append(out, m)
	}
	return out
}

// matchFingerprint finds a catalogued drive whose recorded OS identity
// matches the volume. A UUID match needs a similar capacity too, so a
// reformatted or cloned disk with a copied UUID of a different size is not
// confused with the original.
func matchFingerprint(v Volume, known []catalog.Drive) *catalog.Drive {
	for _, d := range known {
		if d.UUID != "" && v.UUID != "" && strings.EqualFold(d.UUID, v.UUID) && similarSize(d.Capacity, v.Capacity) {
			d := d
			return &d
		}
	}
	for _, d := range known {
		if d.HardwareID != "" && v.HardwareID != "" && d.HardwareID == v.HardwareID &&
			d.VolumeName == v.Label && d.FSType == v.FSType && similarSize(d.Capacity, v.Capacity) {
			d := d
			return &d
		}
	}
	return nil
}

func similarSize(a, b uint64) bool {
	if a == 0 || b == 0 {
		return true
	}
	if a > b {
		a, b = b, a
	}
	return float64(b-a)/float64(b) < 0.02
}

// Register adds a connected volume to the catalog (or refreshes an existing
// entry) and, unless noMarker is set, writes the .drive-atlas-id marker.
// It returns the stored drive and a warning if the marker could not be written.
func Register(store *catalog.Store, v Volume, label string, noMarker bool) (catalog.Drive, string, error) {
	var others []Volume
	if vols, err := List(); err == nil {
		for _, o := range vols {
			if o.MountPoint != v.MountPoint {
				others = append(others, o)
			}
		}
	}
	return RegisterAmong(store, v, others, label, noMarker)
}

// RegisterAmong is Register with an explicit list of the other connected
// volumes, used to notice when v carries a cloned .drive-atlas-id marker.
func RegisterAmong(store *catalog.Store, v Volume, others []Volume, label string, noMarker bool) (catalog.Drive, string, error) {
	matches := Identify(append(append([]Volume(nil), others...), v), store.Drives())
	m := matches[len(matches)-1]
	var d catalog.Drive
	if m.Drive != nil {
		d = *m.Drive
	} else {
		id := ""
		if m.Marker != nil && !m.Clone {
			id = m.Marker.ID // drive was catalogued on another computer
		}
		if id == "" {
			id = NewID()
		}
		d = catalog.Drive{ID: id, CreatedAt: time.Now()}
	}
	if label != "" {
		d.Label = label
	}
	if d.Label == "" {
		if m.Marker != nil && m.Marker.Label != "" {
			d.Label = m.Marker.Label
		} else {
			d.Label = v.Display()
		}
	}
	ApplyVolume(&d, v)
	if v.System && d.Role == "" {
		d.Role = "system"
	}

	warning := ""
	if OwnDisk(v) {
		noMarker = true // never write to the root of the OS disk or the home partition
	}
	if !noMarker && (m.Marker == nil || m.Marker.ID != d.ID || m.Clone || (label != "" && m.Marker.Label != label)) {
		created := time.Now()
		if m.Marker != nil && m.Marker.ID == d.ID {
			created = m.Marker.Created
		}
		if err := WriteMarker(v.MountPoint, Marker{ID: d.ID, Label: d.Label, Created: created}); err != nil {
			warning = fmt.Sprintf("could not write %s (%v); the drive will be recognised by its fingerprint instead", MarkerName, err)
		} else {
			d.HasMarker = true
		}
	} else if m.Marker != nil && m.Marker.ID == d.ID {
		d.HasMarker = true
	}
	if err := store.PutDrive(d); err != nil {
		return d, warning, err
	}
	return d, warning, nil
}

// ApplyVolume copies what the OS currently reports into the catalog drive.
func ApplyVolume(d *catalog.Drive, v Volume) {
	d.VolumeName = v.Label
	d.FSType = v.FSType
	if v.UUID != "" {
		d.UUID = v.UUID
	}
	if v.HardwareID != "" {
		d.HardwareID = v.HardwareID
	}
	if v.Capacity != 0 {
		d.Capacity = v.Capacity
	}
	if v.Free != 0 || v.Capacity != 0 {
		d.FreeBytes = v.Free
	}
	d.LastMount = v.MountPoint
	d.LastSeen = time.Now()
}

// Connected returns the set of catalogued drive IDs that are connected now,
// mapped to their current mount point.
func Connected(store *catalog.Store) (map[string]Volume, []Match, error) {
	vols, err := List()
	if err != nil {
		return nil, nil, err
	}
	matches := Identify(vols, store.Drives())
	online := map[string]Volume{}
	for i := range matches {
		m := &matches[i]
		if m.Drive != nil {
			migrateFolder(store, m.Drive, m.Volume)
			if m.Drive.Folder != "" {
				m.Drive = nil // now a folder entry, added below
				continue
			}
			online[m.Drive.ID] = m.Volume
		}
	}
	// Folders on this computer's own disk are online whenever they exist.
	host := hostname()
	for _, d := range store.Drives() {
		if d.Folder == "" || !onThisComputer(d, host) {
			continue
		}
		if st, err := os.Stat(d.Folder); err != nil || !st.IsDir() {
			continue
		}
		d := d
		v := folderVolumeIn(vols, d.Folder)
		online[d.ID] = v
		matches = append(matches, Match{Volume: v, Drive: &d, By: "folder"})
	}
	return online, matches, nil
}

// TouchConnected updates LastSeen/LastMount for every connected catalogued drive.
func TouchConnected(store *catalog.Store, matches []Match) {
	for _, m := range matches {
		if m.Drive == nil {
			continue
		}
		v := m.Volume
		_ = store.UpdateDrive(m.Drive.ID, func(d *catalog.Drive) { ApplyVolume(d, v) })
	}
}

// ResolveMount finds the connected volume whose mount point contains p
// (longest match wins).
func ResolveMount(p string) (Volume, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return Volume{}, err
	}
	vols, err := List()
	if err != nil {
		return Volume{}, err
	}
	best := -1
	for i, v := range vols {
		mp := v.MountPoint
		if pathHasPrefix(abs, mp) && (best < 0 || len(mp) > len(vols[best].MountPoint)) {
			best = i
		}
	}
	if best < 0 {
		return Volume{}, errors.New("no mounted volume contains " + abs)
	}
	return vols[best], nil
}

func pathHasPrefix(p, prefix string) bool {
	if isCaseInsensitiveFS() {
		p, prefix = strings.ToLower(p), strings.ToLower(prefix)
	}
	if p == prefix {
		return true
	}
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(p, prefix)
}

// Watcher polls for drives being connected or disconnected. Polling every
// couple of seconds works the same on every OS and costs next to nothing.
type Watcher struct {
	Interval time.Duration
	prev     map[string]Volume
}

// Event is a change in the set of connected volumes.
type Event struct {
	Connected bool
	Volume    Volume
}

// Poll returns the events since the previous call (the first call reports
// nothing but records the initial state).
func (w *Watcher) Poll() ([]Event, []Volume, error) {
	vols, err := List()
	if err != nil {
		return nil, nil, err
	}
	cur := map[string]Volume{}
	for _, v := range vols {
		cur[v.MountPoint+"|"+v.UUID] = v
	}
	var evs []Event
	if w.prev != nil {
		for k, v := range cur {
			if _, ok := w.prev[k]; !ok {
				evs = append(evs, Event{Connected: true, Volume: v})
			}
		}
		for k, v := range w.prev {
			if _, ok := cur[k]; !ok {
				evs = append(evs, Event{Connected: false, Volume: v})
			}
		}
	}
	w.prev = cur
	return evs, vols, nil
}
