//go:build windows

package drives

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrives      = kernel32.NewProc("GetLogicalDrives")
	procGetDriveTypeW         = kernel32.NewProc("GetDriveTypeW")
	procGetVolumeInformationW = kernel32.NewProc("GetVolumeInformationW")
	procGetDiskFreeSpaceExW   = kernel32.NewProc("GetDiskFreeSpaceExW")
	procSetFileAttributesW    = kernel32.NewProc("SetFileAttributesW")
	procSetErrorMode          = kernel32.NewProc("SetErrorMode")
)

const (
	driveRemovable = 2
	driveFixed     = 3
	driveRemote    = 4
	driveCDROM     = 5
	driveRAMDisk   = 6

	semFailCriticalErrors = 0x0001
	fileAttributeHidden   = 0x2
)

func listVolumes() ([]Volume, error) {
	// Don't pop up "insert a disk" dialogs for empty card readers.
	procSetErrorMode.Call(semFailCriticalErrors)

	mask, _, _ := procGetLogicalDrives.Call()
	if mask == 0 {
		return nil, fmt.Errorf("GetLogicalDrives failed")
	}
	sysDrive := strings.ToUpper(strings.TrimSuffix(os.Getenv("SystemDrive"), `\`))
	var out []Volume
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		letter := string(rune('A' + i))
		root := letter + `:\`
		rootp, _ := syscall.UTF16PtrFromString(root)
		dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(rootp)))
		switch dt {
		case driveRemovable, driveFixed, driveRemote, driveCDROM, driveRAMDisk:
		default:
			continue
		}
		var (
			nameBuf [261]uint16
			fsBuf   [261]uint16
			serial  uint32
			maxComp uint32
			flags   uint32
		)
		r, _, _ := procGetVolumeInformationW.Call(
			uintptr(unsafe.Pointer(rootp)),
			uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(len(nameBuf)),
			uintptr(unsafe.Pointer(&serial)),
			uintptr(unsafe.Pointer(&maxComp)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&fsBuf[0])), uintptr(len(fsBuf)),
		)
		if r == 0 {
			continue // no media (empty card reader / DVD drive)
		}
		var freeAvail, total, totalFree uint64
		procGetDiskFreeSpaceExW.Call(uintptr(unsafe.Pointer(rootp)),
			uintptr(unsafe.Pointer(&freeAvail)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&totalFree)))
		v := Volume{
			MountPoint: root,
			Device:     letter + ":",
			Label:      syscall.UTF16ToString(nameBuf[:]),
			FSType:     strings.ToLower(syscall.UTF16ToString(fsBuf[:])),
			UUID:       fmt.Sprintf("%04X-%04X", serial>>16, serial&0xffff),
			Capacity:   total,
			Free:       freeAvail,
			Removable:  dt == driveRemovable,
			System:     letter+":" == sysDrive,
		}
		out = append(out, v)
	}
	return out, nil
}

func hideFile(p string) {
	pp, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return
	}
	procSetFileAttributesW.Call(uintptr(unsafe.Pointer(pp)), fileAttributeHidden)
}

func isCaseInsensitiveFS() bool { return true }
