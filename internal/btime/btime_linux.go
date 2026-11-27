//go:build linux && (amd64 || arm64 || 386 || arm || riscv64 || loong64 || ppc64le || ppc64 || s390x)

package btime

import (
	"encoding/binary"
	"io/fs"
	"syscall"
	"time"
	"unsafe"
)

const (
	atFDCWD           = -100
	atSymlinkNoFollow = 0x100
	atStatxDontSync   = 0x4000
	statxBtime        = 0x800
)

func get(path string, _ fs.FileInfo) (time.Time, bool) {
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return time.Time{}, false
	}
	var buf [256]byte // struct statx
	fd := atFDCWD
	_, _, e := syscall.Syscall6(sysStatx, uintptr(fd), uintptr(unsafe.Pointer(p)),
		atSymlinkNoFollow|atStatxDontSync, statxBtime, uintptr(unsafe.Pointer(&buf[0])), 0)
	if e != 0 {
		return time.Time{}, false
	}
	mask := binary.NativeEndian.Uint32(buf[0:4])
	if mask&statxBtime == 0 {
		return time.Time{}, false // this file system doesn't record it
	}
	sec := int64(binary.NativeEndian.Uint64(buf[80:88])) // stx_btime.tv_sec
	nsec := int64(binary.NativeEndian.Uint32(buf[88:92]))
	return time.Unix(sec, nsec), true
}
