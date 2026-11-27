//go:build !unix

package scan

import "io/fs"

func deviceID(fs.FileInfo) (uint64, bool) { return 0, false }
