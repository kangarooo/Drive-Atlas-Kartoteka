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
	f, err := os.OpenFile(p, flag, 0o644)
	if err != nil {
		return nil, false, err
	}
	const fNoCache = 48 // F_NOCACHE: don't keep this file in the cache
	_, _, e := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), fNoCache, 1)
	return f, e == 0, nil
}
