//go:build !linux && !darwin && !windows

package diskcheck

import "os"

func openDirect(p string, write bool) (*os.File, bool, error) {
	flag := os.O_RDONLY
	if write {
		flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(p, flag, 0o644)
	return f, false, err
}
