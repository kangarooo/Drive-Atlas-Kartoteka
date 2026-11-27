package drives

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Folders on this computer's own disk.
//
// The system disk (and a separate /home partition) is never catalogued as a
// whole and never gets a .drive-atlas-id marker. Instead the home folder, or any
// folder inside it, is catalogued as its own entry: a catalog.Drive with
// Folder set to the folder's absolute path. Each such folder has its own ID,
// so ~ and ~/Pictures can both be catalogued without replacing each other,
// and they are "online" whenever they exist on the computer they belong to.

// HomeDir returns the user's home folder, with symbolic links resolved
// (e.g. /home -> /var/home on Fedora Silverblue).
func HomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if home == "" {
		return "", errors.New("the home folder is not known ($HOME is empty)")
	}
	return resolvePath(home)
}

func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	return filepath.Clean(abs), nil
}

// ExpandPath expands a leading "~" (also "~/x" and "~\x") to the home folder
// and makes the path absolute.
func ExpandPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	if p == "" {
		return "", errors.New("no folder given")
	}
	return filepath.Abs(p)
}

// SafeFolder checks that p is a folder that may be catalogued from this
// computer's own disk – the home folder or a folder inside it – and returns
// its absolute path with links resolved.
func SafeFolder(p string) (string, error) {
	abs, err := ExpandPath(p)
	if err != nil {
		return "", err
	}
	abs, err = resolvePath(abs)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", errors.New(abs + " is not a folder")
	}
	home, err := HomeDir()
	if err != nil {
		return "", err
	}
	if !pathHasPrefix(abs, home) {
		return "", errors.New(abs + " is on this computer's own disk but outside your home folder (" + home +
			"); only the home folder and folders inside it can be catalogued there")
	}
	return abs, nil
}

// OwnDisk reports whether v is part of this computer itself: the system
// volume, or the volume holding the home folder (e.g. a separate /home
// partition). Such volumes are only catalogued folder by folder.
func OwnDisk(v Volume) bool {
	if v.System {
		return true
	}
	if v.Removable || v.MountPoint == "" {
		return false
	}
	home, err := HomeDir()
	if err != nil {
		return false
	}
	return pathHasPrefix(home, v.MountPoint)
}

// IsFolder reports whether d is a folder on a computer's own disk.
func IsFolder(d catalog.Drive) bool { return d.Folder != "" }

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// onThisComputer reports whether folder entry d belongs to this computer.
func onThisComputer(d catalog.Drive, host string) bool {
	return d.Host == "" || host == "" || strings.EqualFold(d.Host, host)
}

// FolderVolume describes a catalogued folder as a Volume whose MountPoint is
// the folder itself, with the free space of the disk it is on.
func FolderVolume(folder string) Volume {
	vols, _ := List()
	return folderVolumeIn(vols, folder)
}

func folderVolumeIn(vols []Volume, folder string) Volume {
	best := -1
	for i, v := range vols {
		if pathHasPrefix(folder, v.MountPoint) && (best < 0 || len(v.MountPoint) > len(vols[best].MountPoint)) {
			best = i
		}
	}
	v := Volume{System: true}
	if best >= 0 {
		v = vols[best]
	}
	v.MountPoint = folder
	v.Label = filepath.Base(folder)
	return v
}

// HomeCatalogued reports whether the home folder is already catalogued on
// this computer.
func HomeCatalogued(store *catalog.Store) bool {
	home, err := HomeDir()
	if err != nil {
		return true // nothing to offer
	}
	host := hostname()
	for _, d := range store.Drives() {
		if d.Folder != "" && onThisComputer(d, host) && samePath(d.Folder, home) {
			return true
		}
	}
	return false
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if isCaseInsensitiveFS() {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// DefaultFolderLabel is the label used for a folder when none is given.
func DefaultFolderLabel(folder string) string {
	host := hostname()
	name := "This computer"
	if home, err := HomeDir(); err != nil || !samePath(home, folder) {
		name = filepath.Base(folder)
	}
	if host != "" {
		name += " (" + host + ")"
	}
	return name
}

// AddFolder catalogues a folder on this computer's own disk (see SafeFolder)
// as its own entry, or updates the existing entry for the same folder.
// Nothing is written to the folder.
func AddFolder(store *catalog.Store, p, label string) (catalog.Drive, error) {
	abs, err := SafeFolder(p)
	if err != nil {
		return catalog.Drive{}, err
	}
	host := hostname()
	var d catalog.Drive
	found := false
	for _, k := range store.Drives() {
		if k.Folder != "" && onThisComputer(k, host) && samePath(k.Folder, abs) {
			d, found = k, true
			break
		}
	}
	if !found {
		d = catalog.Drive{ID: NewID(), CreatedAt: time.Now()}
	}
	d.Folder, d.Host = abs, host
	if label = strings.TrimSpace(label); label != "" {
		d.Label = label
	}
	if d.Label == "" {
		d.Label = DefaultFolderLabel(abs)
	}
	ApplyVolume(&d, FolderVolume(abs))
	d.HasMarker = false
	if err := store.PutDrive(d); err != nil {
		return d, err
	}
	return d, nil
}

// migrateFolder turns a home folder catalogued by v0.3 and earlier (the
// whole system volume with a scan root) into a folder entry. Entry paths are
// already relative to the scan root, so the file list stays valid.
func migrateFolder(store *catalog.Store, d *catalog.Drive, v Volume) {
	if d.Folder != "" || d.ScanRoot == "" || !(d.Role == "system" || OwnDisk(v)) {
		return
	}
	folder := filepath.Join(v.MountPoint, filepath.FromSlash(d.ScanRoot))
	if st, err := os.Stat(folder); err != nil || !st.IsDir() {
		return
	}
	host := hostname()
	_ = store.UpdateDrive(d.ID, func(dd *catalog.Drive) {
		dd.Folder, dd.Host, dd.ScanRoot = folder, host, ""
		if dd.Role == "system" {
			dd.Role = ""
		}
	})
	d.Folder, d.Host, d.ScanRoot = folder, host, ""
	if d.Role == "system" {
		d.Role = ""
	}
}
