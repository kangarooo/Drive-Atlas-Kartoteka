package diskcheck

import (
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
)

func systemChecks(v drives.Volume) []Item {
	letter := strings.TrimRight(v.MountPoint, `:\`)
	if len(letter) != 1 {
		return nil
	}
	out, err := run(20*time.Second, "chkntfs", letter+":")
	if err != nil {
		return nil
	}
	s := strings.ToLower(string(out))
	switch {
	case strings.Contains(s, "is dirty"):
		return []Item{{ID: "dirty", Name: "File system", Level: Warn, Text: "marked as damaged (dirty) – run  chkdsk " + letter + ": /f  as administrator before you rely on it"}}
	case strings.Contains(s, "not dirty"):
		return []Item{{ID: "dirty", Name: "File system", Level: OK, Text: "clean"}}
	}
	return nil
}
