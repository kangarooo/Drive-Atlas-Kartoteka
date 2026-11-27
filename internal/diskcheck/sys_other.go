//go:build !linux && !windows && !darwin

package diskcheck

import "github.com/kangarooo/drive-atlas-kartoteka/internal/drives"

func systemChecks(v drives.Volume) []Item { return nil }
