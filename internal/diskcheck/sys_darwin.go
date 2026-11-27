package diskcheck

import (
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
)

func systemChecks(v drives.Volume) []Item {
	var out []Item
	if b, err := run(10*time.Second, "mount"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, " on "+v.MountPoint+" (") {
				if strings.Contains(l, "read-only") && !strings.Contains(l, "ntfs") {
					out = append(out, Item{ID: "mount", Name: "Mounted", Level: Warn, Text: "read-only – run First Aid in Disk Utility"})
				} else if strings.Contains(l, "ntfs") {
					out = append(out, Item{ID: "mount", Name: "Mounted", Level: Info, Text: "NTFS: macOS can only read it, not write"})
				} else {
					out = append(out, Item{ID: "mount", Name: "Mounted", Level: OK, Text: "read and write"})
				}
			}
		}
	}
	if b, err := run(10*time.Second, "diskutil", "info", v.MountPoint); err == nil {
		kv := map[string]string{}
		for _, l := range strings.Split(string(b), "\n") {
			if k, val, ok := strings.Cut(strings.TrimSpace(l), ":"); ok {
				kv[strings.TrimSpace(k)] = strings.TrimSpace(val)
			}
		}
		if p := kv["Protocol"]; p != "" {
			kind := "SSD or flash"
			if kv["Solid State"] == "No" {
				kind = "spinning hard drive"
			}
			out = append(out, Item{ID: "link", Name: "Connection", Level: OK, Text: kind + " over " + p})
		}
	}
	return out
}
