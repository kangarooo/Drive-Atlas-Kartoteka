package diskcheck

import (
	"os"
	"syscall"
)

func openDirect(p string, write bool) (*os.File, bool, error) {
	flag := os.O_RDONLY
	if write {
		flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	if f, err := os.OpenFile(p, flag|syscall.O_DIRECT, 0o644); err == nil {
		return f, true, nil
	}
	f, err := os.OpenFile(p, flag, 0o644) // FUSE file systems (ntfs-3g, exfat-fuse) refuse O_DIRECT
	return f, false, err
}
