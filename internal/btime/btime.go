// Package btime reads when a file was created ("birth time"), which the Go
// standard library does not expose. It is available on Windows, macOS,
// FreeBSD/NetBSD and on Linux (kernel 4.11+, via statx) when the file system
// records it (ext4, btrfs, xfs, NTFS, exFAT, APFS, HFS+ do; FAT and some
// network shares may not).
package btime

import (
	"io/fs"
	"time"
)

// Get returns the creation time of the file at path (fi is its Lstat info,
// used where the OS already put the time there). ok is false when the time
// is not available.
func Get(path string, fi fs.FileInfo) (t time.Time, ok bool) {
	t, ok = get(path, fi)
	if !ok || t.IsZero() || t.Unix() <= 0 {
		return time.Time{}, false
	}
	return t, true
}
