//go:build linux && (amd64 || arm64)

package diskcheck

import (
	"os"
	"syscall"
)

// dropCache asks the kernel to forget the file's cached pages (they are on
// the disk already), so reading measures the drive.
func dropCache(p string) {
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	const dontNeed = 4 // POSIX_FADV_DONTNEED
	_, _, _ = syscall.Syscall6(syscall.SYS_FADVISE64, f.Fd(), 0, 0, dontNeed, 0, 0)
}
