//go:build unix

package scan

import (
	"io/fs"
	"syscall"
)

// deviceID returns the file system device of a file, used to avoid walking
// into other drives mounted inside the one being scanned.
func deviceID(fi fs.FileInfo) (uint64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true
}
