//go:build darwin

package drives

import (
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	mntLocal  = 0x00001000
	mntRootFS = 0x00004000
)

var darwinSkipFS = map[string]bool{"devfs": true, "autofs": true, "nullfs": true, "lifs": false}

func cstr(b []int8) string {
	n := 0
	for n < len(b) && b[n] != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(unsafe.Pointer(&b[0])), n))
}

type diskInfo struct {
	uuid, name, media, fs string
	removable, internal   bool
}

var (
	infoMu    sync.Mutex
	infoCache = map[string]diskInfo{}
)

var plistRe = regexp.MustCompile(`<key>([^<]+)</key>\s*<(string|true|false|integer)/?>([^<]*)`)

// diskutilInfo asks diskutil for the volume UUID and media details. Results
// are cached per device for the life of the process.
func diskutilInfo(device, mount string) diskInfo {
	infoMu.Lock()
	if di, ok := infoCache[device+"|"+mount]; ok {
		infoMu.Unlock()
		return di
	}
	infoMu.Unlock()
	var di diskInfo
	out, err := hidecmd.Command("diskutil", "info", "-plist", mount).Output()
	if err == nil {
		for _, m := range plistRe.FindAllStringSubmatch(string(out), -1) {
			key, kind, val := m[1], m[2], m[3]
			switch key {
			case "VolumeUUID":
				di.uuid = val
			case "VolumeName":
				di.name = val
			case "MediaName", "IORegistryEntryName":
				if di.media == "" {
					di.media = val
				}
			case "FilesystemType":
				di.fs = val
			case "RemovableMediaOrExternalDevice", "Ejectable":
				if kind == "true" {
					di.removable = true
				}
			case "Internal":
				di.internal = kind == "true"
			}
		}
	}
	infoMu.Lock()
	infoCache[device+"|"+mount] = di
	infoMu.Unlock()
	return di
}

func listVolumes() ([]Volume, error) {
	n, err := syscall.Getfsstat(nil, 1 /* MNT_WAIT */)
	if err != nil {
		return nil, err
	}
	buf := make([]syscall.Statfs_t, n)
	n, err = syscall.Getfsstat(buf, 2 /* MNT_NOWAIT */)
	if err != nil {
		return nil, err
	}
	var out []Volume
	for _, st := range buf[:n] {
		fstype := cstr(st.Fstypename[:])
		mp := cstr(st.Mntonname[:])
		from := cstr(st.Mntfromname[:])
		if darwinSkipFS[fstype] {
			continue
		}
		if strings.HasPrefix(mp, "/System/Volumes/") || strings.HasPrefix(mp, "/private/var/") ||
			strings.HasPrefix(mp, "/Library/Developer/CoreSimulator") {
			continue
		}
		local := st.Flags&mntLocal != 0
		if !local && !strings.HasPrefix(fstype, "smb") && !strings.HasPrefix(fstype, "nfs") && fstype != "afpfs" {
			continue
		}
		v := Volume{
			MountPoint: mp,
			Device:     strings.TrimPrefix(from, "/dev/"),
			FSType:     fstype,
			Capacity:   st.Blocks * uint64(st.Bsize),
			Free:       st.Bavail * uint64(st.Bsize),
			System:     st.Flags&mntRootFS != 0 || mp == "/",
		}
		if v.Capacity == 0 {
			continue
		}
		di := diskutilInfo(v.Device, mp)
		v.UUID = di.uuid
		v.Label = di.name
		if v.Label == "" && mp != "/" {
			v.Label = mp[strings.LastIndex(mp, "/")+1:]
		}
		v.HardwareID = di.media
		v.Removable = di.removable || (!di.internal && strings.HasPrefix(mp, "/Volumes/"))
		out = append(out, v)
	}
	return out, nil
}

func hideFile(p string) {
	_ = hidecmd.Command("chflags", "hidden", p).Run()
}

func isCaseInsensitiveFS() bool { return true }
