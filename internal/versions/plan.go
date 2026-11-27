package versions

import (
	"path"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

// Plan modes.
const (
	RenameInPlace = "rename"  // give side versions clear names where they are
	Collect       = "collect" // gather them in a _versions folder next to the main one
)

// Plan turns a family into steps: side versions get their suggested names,
// either where they are or in "_versions" next to the main version (moved
// on the same drive, copied from other drives). Plain copies are left alone,
// and nothing is deleted.
func Plan(f Family, mode string) ops.Plan {
	p := ops.Plan{Kind: "versions", Title: "Versions of " + f.Name}
	if len(f.Members) == 0 {
		return p
	}
	main := f.Members[0]
	for _, m := range f.Members[1:] {
		if m.Suggested == "" {
			continue
		}
		switch mode {
		case Collect:
			to := path.Join(path.Dir(main.Path), "_versions", m.Suggested)
			if path.Dir(main.Path) == "." {
				to = path.Join("_versions", m.Suggested)
			}
			op, toDrive := ops.OpMove, ""
			if m.DriveID != main.DriveID {
				op, toDrive = ops.OpCopy, main.DriveID
			}
			p.Steps = append(p.Steps, ops.Step{Op: op, Drive: m.DriveID, From: m.Path, ToDrive: toDrive, To: to,
				Note: "older version, kept next to the main one"})
		default:
			to := path.Join(path.Dir(m.Path), m.Suggested)
			if path.Dir(m.Path) == "." {
				to = m.Suggested
			}
			p.Steps = append(p.Steps, ops.Step{Op: ops.OpMove, Drive: m.DriveID, From: m.Path, To: to,
				Note: "older version, renamed so it's clear which one is current"})
		}
	}
	return p
}
