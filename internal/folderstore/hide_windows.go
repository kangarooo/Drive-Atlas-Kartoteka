//go:build windows

package folderstore

import "syscall"

func hide(p string) {
	if pp, err := syscall.UTF16PtrFromString(p); err == nil {
		_ = syscall.SetFileAttributes(pp, syscall.FILE_ATTRIBUTE_HIDDEN)
	}
}
