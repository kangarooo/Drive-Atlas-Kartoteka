package diskcheck

import (
	"os"
	"syscall"
)

func openDirect(p string, write bool) (*os.File, bool, error) {
	const noBuffering, writeThrough = 0x20000000, 0x80000000
	name, err := syscall.UTF16PtrFromString(p)
	if err == nil {
		access, create := uint32(syscall.GENERIC_READ), uint32(syscall.OPEN_EXISTING)
		if write {
			access, create = syscall.GENERIC_WRITE, syscall.CREATE_ALWAYS
		}
		h, err := syscall.CreateFile(name, access, syscall.FILE_SHARE_READ, nil, create, syscall.FILE_ATTRIBUTE_NORMAL|noBuffering|writeThrough, 0)
		if err == nil {
			return os.NewFile(uintptr(h), p), true, nil
		}
	}
	flag := os.O_RDONLY
	if write {
		flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(p, flag, 0o644)
	return f, false, err
}
