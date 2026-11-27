//go:build linux

package drives

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Real (block-device backed or network) file systems worth showing.
var linuxRealFS = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true,
	"vfat": true, "fat": true, "msdos": true, "exfat": true, "ntfs": true,
	"ntfs3": true, "fuseblk": true, "hfs": true, "hfsplus": true, "apfs": true,
	"f2fs": true, "zfs": true, "jfs": true, "reiserfs": true, "udf": true,
	"iso9660": true, "nfs": true, "nfs4": true, "cifs": true, "smb3": true,
	"bcachefs": true,
}

// Mount points that are part of the operating system, never user drives:
// boot and EFI partitions, recovery, system folders, snaps and containers.
var linuxSkipPrefixes = []string{"/proc", "/sys", "/dev", "/run/user", "/snap", "/boot", "/efi",
	"/recovery", "/usr", "/var", "/tmp", "/opt", "/etc", "/root", "/lib", "/bin", "/sbin", "/nix"}

func listVolumes() ([]Volume, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()

	byUUID := linkMap("/dev/disk/by-uuid")
	byLabel := linkMap("/dev/disk/by-label")
	byID := linkMap("/dev/disk/by-id")

	seenDev := map[string]bool{}
	var out []Volume
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		// 36 35 98:0 /mnt1 /mnt2 rw,noatime master:1 - ext3 /dev/root rw,errors=continue
		line := sc.Text()
		sep := strings.Index(line, " - ")
		if sep < 0 {
			continue
		}
		left := strings.Fields(line[:sep])
		right := strings.Fields(line[sep+3:])
		if len(left) < 5 || len(right) < 2 {
			continue
		}
		root := unescapeMount(left[3])
		mp := unescapeMount(left[4])
		fstype := right[0]
		source := unescapeMount(right[1])
		if !linuxRealFS[fstype] {
			continue
		}
		if root != "/" && !subvolumeRoot(fstype, mp) { // bind mount of a sub-directory
			continue
		}
		skip := false
		for _, p := range linuxSkipPrefixes {
			if mp == p || strings.HasPrefix(mp, p+"/") {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		dev := source
		if r, err := filepath.EvalSymlinks(source); err == nil {
			dev = r
		}
		if strings.HasPrefix(dev, "/dev/") {
			if seenDev[dev] { // same device mounted twice, keep the first
				continue
			}
			seenDev[dev] = true
		}
		v := Volume{MountPoint: mp, Device: dev, FSType: fstype, System: mp == "/"}
		v.UUID = byUUID[dev]
		v.Label = byLabel[dev]
		v.HardwareID = hardwareID(byID, dev)
		v.Removable = isRemovable(dev)
		var st syscall.Statfs_t
		if err := syscall.Statfs(mp, &st); err == nil {
			v.Capacity = uint64(st.Blocks) * uint64(st.Bsize)
			v.Free = uint64(st.Bavail) * uint64(st.Bsize)
		}
		if v.Capacity == 0 && !strings.HasPrefix(fstype, "nfs") && fstype != "cifs" && fstype != "smb3" {
			continue
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

// subvolumeRoot reports mounts whose root is not "/" but that are still real
// volumes: btrfs/bcachefs subvolumes (Fedora, openSUSE and others mount / and
// /home as subvolumes "/root", "/@", "/@home"), and the root file system of a
// container or WSL.
func subvolumeRoot(fstype, mp string) bool {
	return fstype == "btrfs" || fstype == "bcachefs" || mp == "/"
}

// linkMap maps resolved device paths to the names of the symlinks pointing
// at them in a /dev/disk/by-* directory.
func linkMap(dir string) map[string]string {
	m := map[string]string{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return m
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		name := unescapeUdev(e.Name())
		if old, ok := m[r]; ok && len(old) >= len(name) {
			continue // prefer the longest (most descriptive) id
		}
		m[r] = name
	}
	return m
}

// hardwareID picks a stable "bus-model_serial" id for the disk a partition
// belongs to, e.g. "usb-WD_My_Passport_25E2_57584...-0:0".
func hardwareID(byID map[string]string, dev string) string {
	id := byID[dev]
	if id == "" {
		return ""
	}
	if i := strings.LastIndex(id, "-part"); i > 0 {
		id = id[:i]
	}
	if strings.HasPrefix(id, "wwn-") || strings.HasPrefix(id, "dm-") || strings.HasPrefix(id, "lvm-") {
		return ""
	}
	return id
}

func isRemovable(dev string) bool {
	name := filepath.Base(dev)
	sys := filepath.Join("/sys/class/block", name)
	real, err := filepath.EvalSymlinks(sys)
	if err != nil {
		return false
	}
	for _, p := range []string{real, filepath.Dir(real)} {
		if b, err := os.ReadFile(filepath.Join(p, "removable")); err == nil {
			if strings.TrimSpace(string(b)) == "1" {
				return true
			}
		}
	}
	// USB hard drives usually report removable=0; look at the bus instead.
	return strings.Contains(real, "/usb")
}

// unescapeMount decodes the octal escapes used in /proc mount tables (\040 = space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// unescapeUdev decodes the \x20 style escapes udev uses in by-label names.
func unescapeUdev(s string) string {
	if !strings.Contains(s, `\x`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && s[i+1] == 'x' {
			if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func hideFile(string) {}

func isCaseInsensitiveFS() bool { return false }
