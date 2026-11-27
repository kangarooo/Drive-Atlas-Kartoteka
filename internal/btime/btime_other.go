//go:build !darwin && !freebsd && !netbsd && !windows && !(linux && (amd64 || arm64 || 386 || arm || riscv64 || loong64 || ppc64le || ppc64 || s390x))

package btime

import (
	"io/fs"
	"time"
)

func get(string, fs.FileInfo) (time.Time, bool) { return time.Time{}, false }
