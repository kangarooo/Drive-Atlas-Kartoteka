package protect

import (
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// Disk images: whole-disk or partition copies (.img, .dd, and on Windows
// .vhd/.vhdx/.iso) are opened read-only with the system's own tools, so
// their partitions show up as drives – browse them, add them to the
// catalog, or import a user folder from them into this computer.

// Mounted is an opened disk image.
type Mounted struct {
	Image   string   `json:"image"`
	Device  string   `json:"device"`  // /dev/loop5, /dev/disk7, or the image on Windows
	Volumes []string `json:"volumes"` // where its partitions are mounted
}

// IsClonezilla reports whether dir is a Clonezilla image folder.
func IsClonezilla(dir string) bool {
	for _, f := range []string{"clonezilla-img", "disk", "parts"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil && f != "clonezilla-img" {
			return false
		}
	}
	m, _ := filepath.Glob(filepath.Join(dir, "*-ptcl-img*"))
	return len(m) > 0 || exists(filepath.Join(dir, "clonezilla-img"))
}

// ClonezillaHelp explains what to do with a Clonezilla image.
const ClonezillaHelp = "This is a Clonezilla image (partclone format): files can't be read from it directly. " +
	"Restore it with Clonezilla or Rescuezilla (onto a disk, or onto a smaller disk with expert options -icds -k1 after " +
	"shrinking with GParted), or turn one partition into a raw image with  cat sda1.*-ptcl-img.gz.* | gzip -d | " +
	"partclone.restore -W -s - -o sda1.img  and open that .img here."

var compressedImage = regexp.MustCompile(`(?i)\.(img|dd|raw|bin)\.(gz|bz2|zst)$`)

// Unpack decompresses a compressed image (.img.gz, .img.bz2, .img.zst)
// into dir and returns the new file.
func Unpack(image, dir string) (string, error) {
	m := compressedImage.FindStringSubmatch(image)
	if m == nil {
		return "", errors.New("not a compressed image (.img.gz, .img.bz2 or .img.zst)")
	}
	out := filepath.Join(dir, strings.TrimSuffix(filepath.Base(image), "."+m[2]))
	if exists(out) {
		return "", errors.New(out + " exists already")
	}
	in, err := os.Open(image)
	if err != nil {
		return "", err
	}
	defer in.Close()
	var r io.Reader
	switch strings.ToLower(m[2]) {
	case "gz":
		gz, err := gzip.NewReader(bufio.NewReader(in))
		if err != nil {
			return "", err
		}
		r = gz
	case "bz2":
		r = bzip2.NewReader(bufio.NewReader(in))
	case "zst":
		p, err := exec.LookPath("zstd")
		if err != nil {
			return "", errors.New("install the zstd program to unpack .zst images")
		}
		cmd := hidecmd.Command(p, "-d", "-q", "-o", out, image)
		if b, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("zstd: %s", strings.TrimSpace(string(b)))
		}
		return out, nil
	}
	f, err := os.OpenFile(out+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(out + ".part")
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return out, os.Rename(out+".part", out)
}

var (
	reLoop    = regexp.MustCompile(`as (/dev/loop\d+)`)
	reMounted = regexp.MustCompile(`at (/\S.*?)\.?\s*$`)
)

// MountImage opens a disk image read-only and mounts its partitions.
func MountImage(image string) (Mounted, error) {
	abs, err := filepath.Abs(image)
	if err != nil {
		return Mounted{}, err
	}
	if st, err := os.Stat(abs); err != nil {
		return Mounted{}, err
	} else if st.IsDir() {
		if IsClonezilla(abs) {
			return Mounted{}, errors.New(ClonezillaHelp)
		}
		return Mounted{}, errors.New("that is a folder, not a disk image")
	}
	if compressedImage.MatchString(abs) {
		return Mounted{}, errors.New("this image is compressed: unpack it first (drive-atlas image unpack)")
	}
	m := Mounted{Image: abs}
	switch runtime.GOOS {
	case "linux":
		if os.Geteuid() == 0 {
			return mountAsRoot(m)
		}
		if _, err := exec.LookPath("udisksctl"); err != nil {
			return m, errors.New("udisksctl (udisks2) is needed; or as root: losetup -fP --show -r " + abs + " and mount the partitions read-only")
		}
		out, err := hidecmd.Command("udisksctl", "loop-setup", "--read-only", "-f", abs).CombinedOutput()
		lm := reLoop.FindStringSubmatch(string(out))
		if err != nil || lm == nil {
			if strings.Contains(string(out), "NotAuthorized") {
				return m, errors.New("the system didn't allow opening the image: this works from a desktop session (it may ask for your password); " +
					"over SSH use  sudo losetup -fP --show -r " + abs + "  and mount the partitions read-only, or double-click the image in your file manager (GNOME Disks / KDE Partition Manager)")
			}
			return m, fmt.Errorf("couldn't open the image: %s", strings.TrimSpace(string(out)))
		}
		m.Device = lm[1]
		parts, _ := filepath.Glob(m.Device + "p*")
		if len(parts) == 0 {
			parts = []string{m.Device} // a partition image, or a disk without a partition table
		}
		sort.Strings(parts)
		for _, p := range parts {
			out, err := hidecmd.Command("udisksctl", "mount", "-o", "ro", "-b", p).CombinedOutput()
			if mm := reMounted.FindStringSubmatch(strings.TrimSpace(string(out))); err == nil && mm != nil {
				m.Volumes = append(m.Volumes, mm[1])
			}
		}
	case "darwin":
		out, err := hidecmd.Command("hdiutil", "attach", "-readonly", "-imagekey", "diskimage-class=CRawDiskImage", abs).CombinedOutput()
		if err != nil {
			return m, fmt.Errorf("couldn't open the image: %s", strings.TrimSpace(string(out)))
		}
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Split(line, "\t")
			if len(f) < 1 {
				continue
			}
			dev := strings.TrimSpace(f[0])
			if m.Device == "" && strings.HasPrefix(dev, "/dev/disk") {
				m.Device = dev
			}
			if len(f) >= 3 && strings.HasPrefix(strings.TrimSpace(f[len(f)-1]), "/") {
				m.Volumes = append(m.Volumes, strings.TrimSpace(f[len(f)-1]))
			}
		}
	case "windows":
		ext := strings.ToLower(filepath.Ext(abs))
		if ext != ".vhd" && ext != ".vhdx" && ext != ".iso" {
			return m, errors.New("Windows can't open raw .img/.dd images by itself: use OSFMount (free, read-only) " +
				"to mount it, or 7-Zip to take files out of it; then add the drive letter in Drive Atlas")
		}
		ps := fmt.Sprintf("$d = Mount-DiskImage -ImagePath '%s' -Access ReadOnly -PassThru; ($d | Get-Disk | Get-Partition | Get-Volume).DriveLetter", strings.ReplaceAll(abs, "'", "''"))
		out, err := hidecmd.Command("powershell", "-NoProfile", "-Command", ps).CombinedOutput()
		if err != nil {
			return m, fmt.Errorf("couldn't open the image: %s", strings.TrimSpace(string(out)))
		}
		m.Device = abs
		for _, l := range strings.Fields(string(out)) {
			if len(l) == 1 {
				m.Volumes = append(m.Volumes, l+`:\`)
			}
		}
	default:
		return m, errors.New("opening disk images isn't supported on this system")
	}
	if len(m.Volumes) == 0 {
		return m, errors.New("the image opened, but no partition could be mounted (unknown file system, or encrypted – BitLocker/LUKS/FileVault)")
	}
	return m, nil
}

// UnmountImage closes an image opened by MountImage.
func UnmountImage(m Mounted) error {
	switch runtime.GOOS {
	case "linux":
		for _, v := range m.Volumes {
			_ = hidecmd.Command("umount", v).Run()
		}
		if os.Geteuid() == 0 {
			for _, v := range m.Volumes {
				_ = os.Remove(v) // the mount points made by mountAsRoot
			}
			if out, err := hidecmd.Command("losetup", "-d", m.Device).CombinedOutput(); err != nil {
				return fmt.Errorf("%s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		parts, _ := filepath.Glob(m.Device + "p*")
		for _, p := range append(parts, m.Device) {
			_ = hidecmd.Command("udisksctl", "unmount", "--no-user-interaction", "-b", p).Run()
		}
		if out, err := hidecmd.Command("udisksctl", "loop-delete", "--no-user-interaction", "-b", m.Device).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
	case "darwin":
		if out, err := hidecmd.Command("hdiutil", "detach", m.Device).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
	case "windows":
		ps := fmt.Sprintf("Dismount-DiskImage -ImagePath '%s'", strings.ReplaceAll(m.Image, "'", "''"))
		if out, err := hidecmd.Command("powershell", "-NoProfile", "-Command", ps).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// OldHome is a user folder found on a mounted disk image or old disk.
type OldHome struct {
	Path string `json:"path"`
	User string `json:"user"`
	OS   string `json:"os"` // windows, darwin, linux
}

// FindHomes looks for user folders on a volume (an old system disk or a
// mounted image): Users/<name> (Windows, macOS) and home/<name> (Linux).
func FindHomes(volume string) []OldHome {
	var out []OldHome
	skip := map[string]bool{"Public": true, "Default": true, "Default User": true, "All Users": true, "Shared": true, "Guest": true, "lost+found": true, "desktop.ini": true}
	add := func(dir, os_ string) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range ents {
			if !e.IsDir() || skip[e.Name()] || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			out = append(out, OldHome{Path: filepath.Join(dir, e.Name()), User: e.Name(), OS: os_})
		}
	}
	if exists(filepath.Join(volume, "Windows", "System32")) {
		add(filepath.Join(volume, "Users"), "windows")
	} else if exists(filepath.Join(volume, "System", "Library")) || exists(filepath.Join(volume, "Users")) && !exists(filepath.Join(volume, "home")) {
		add(filepath.Join(volume, "Users"), "darwin")
	}
	if exists(filepath.Join(volume, "home")) && (exists(filepath.Join(volume, "etc")) || exists(filepath.Join(volume, "usr"))) {
		add(filepath.Join(volume, "home"), "linux")
	}
	if exists(filepath.Join(volume, "@home")) { // btrfs root of an openSUSE/Ubuntu install
		add(filepath.Join(volume, "@home"), "linux")
	}
	return out
}

// ImportResult reports an import.
type ImportResult struct {
	Copied  int      `json:"copied"`
	Present int      `json:"present"`
	Kept    int      `json:"kept"`    // a different file with the same name was there; left alone
	Skipped int64    `json:"skipped"` // bytes of caches left out
	Failed  int      `json:"failed"`
	Bytes   int64    `json:"bytes"`
	Errors  []string `json:"errors,omitempty"`
}

// ImportHome copies a user folder from an old disk or image into this
// computer's home folder (or dst): only files that are missing, checked
// after copying, never overwriting, leaving caches out. With only, just
// those sub-folders (e.g. "Documents", "AppData/Roaming/obs-studio").
func ImportHome(src, dst string, only []string, dry bool, progress func(done, total int, name string)) (ImportResult, error) {
	var res ImportResult
	if inside(dst, src) || inside(src, dst) {
		return res, errors.New("the old and the new home folder must not be inside each other")
	}
	var files []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			res.Failed++
			if len(res.Errors) < 50 {
				res.Errors = append(res.Errors, err.Error())
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && rebuild(rel+"/x") && !InLocation(rel+"/x", "") {
				res.Skipped += dirSize(p)
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !selected(rel, only) {
			return nil
		}
		if (rebuild(rel) && !InLocation(rel, "")) || cacheName(rel) {
			if info, err := d.Info(); err == nil {
				res.Skipped += info.Size()
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return res, err
	}
	for i, rel := range files {
		s := filepath.Join(src, filepath.FromSlash(rel))
		t := filepath.Join(dst, filepath.FromSlash(rel))
		info, err := os.Stat(s)
		if err != nil {
			res.Failed++
			continue
		}
		if dry {
			if exists(t) {
				res.Present++
			} else {
				res.Copied++
				res.Bytes += info.Size()
			}
			continue
		}
		sum, err := hashFile(s)
		if err != nil {
			res.Failed++
			if len(res.Errors) < 50 {
				res.Errors = append(res.Errors, rel+": "+err.Error())
			}
			continue
		}
		st, err := copyVerified(s, t, sum)
		switch {
		case err != nil && strings.Contains(err.Error(), "different file"):
			res.Kept++
		case err != nil:
			res.Failed++
			if len(res.Errors) < 50 {
				res.Errors = append(res.Errors, rel+": "+err.Error())
			}
		case st == "already there":
			res.Present++
		default:
			res.Copied++
			res.Bytes += info.Size()
		}
		if progress != nil {
			progress(i+1, len(files), rel)
		}
	}
	return res, nil
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// mountAsRoot opens an image with losetup and mounts its partitions
// read-only under /mnt/drive-atlas-<loop> (Linux, as root).
func mountAsRoot(m Mounted) (Mounted, error) {
	out, err := hidecmd.Command("losetup", "-f", "-P", "-r", "--show", m.Image).CombinedOutput()
	if err != nil {
		return m, fmt.Errorf("losetup: %s", strings.TrimSpace(string(out)))
	}
	m.Device = strings.TrimSpace(string(out))
	_ = hidecmd.Command("udevadm", "settle").Run()
	parts, _ := filepath.Glob(m.Device + "p*")
	if len(parts) == 0 {
		parts = []string{m.Device}
	}
	sort.Strings(parts)
	for _, p := range parts {
		dir := "/mnt/drive-atlas-" + filepath.Base(p)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		if out, err := hidecmd.Command("mount", "-o", "ro", p, dir).CombinedOutput(); err != nil {
			_ = os.Remove(dir)
			_ = out
			continue
		}
		m.Volumes = append(m.Volumes, dir)
	}
	if len(m.Volumes) == 0 {
		_ = hidecmd.Command("losetup", "-d", m.Device).Run()
		return m, errors.New("the image opened, but no partition could be mounted (unknown file system, or encrypted)")
	}
	return m, nil
}
