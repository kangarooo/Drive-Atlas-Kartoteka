package tui

import (
	"fmt"
	"path"
	"path/filepath"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/diff"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
)

// newView makes a view of a drive with its own folder and cursor (the
// right panel can show the same drive as the left one, elsewhere).
func (a *app) newView(d catalog.Drive) *driveView {
	v := &driveView{drive: d, memory: map[string]int{}}
	a.loadView(v)
	return v
}

func (a *app) toggleDual() {
	a.dual = !a.dual
	if !a.dual {
		if a.focus == 2 {
			a.focus = 1
		}
		a.setStatus("One panel")
		return
	}
	if a.right == nil && a.cur != nil {
		a.right = &driveView{drive: a.cur.drive, children: a.cur.children, agg: a.cur.agg, cwd: a.cur.cwd, memory: map[string]int{}}
	}
	if a.right == nil {
		a.sideTarget = 2
		a.focus = 0
		a.setStatus("Two panels: pick a drive for the right panel and press Enter")
		return
	}
	a.focus = 2
	a.setStatus("Two panels: c copy · m move · = compare · u undo · Tab switch")
}

func (a *app) nextFocus(back bool) {
	if !a.dual {
		if a.focus == 0 && a.cur != nil {
			a.focus = 1
		} else {
			a.focus = 0
		}
		return
	}
	order := []int{0, 1, 2}
	i := 0
	for j, f := range order {
		if f == a.focus {
			i = j
		}
	}
	for n := 0; n < 3; n++ {
		if back {
			i = (i + 2) % 3
		} else {
			i = (i + 1) % 3
		}
		f := order[i]
		if f == 1 && a.cur == nil || f == 2 && a.right == nil {
			continue
		}
		a.focus = f
		if f == 0 {
			a.sideTarget = 1
		}
		return
	}
}

// other returns the panel that isn't v.
func (a *app) other(v *driveView) *driveView {
	if v == a.right {
		return a.cur
	}
	return a.right
}

func (a *app) roots() ops.Roots {
	r := ops.Roots{}
	for id, vol := range a.online {
		if d, ok := a.store.Drive(id); ok {
			r[id] = filepath.Join(vol.MountPoint, filepath.FromSlash(d.ScanRoot))
		}
	}
	return r
}

// dualKey handles the two-panel operations; it reports whether k was one.
func (a *app) dualKey(v *driveView, k string) bool {
	switch k {
	case "c", "m":
		dst := a.other(v)
		e, ok := v.selected()
		if !ok || dst == nil {
			a.setStatus("Select a file, and open a folder in the other panel")
			return true
		}
		if e.IsDir {
			a.setStatus("Copy and move work on files; for folders make a plan (drive-atlas folders / flatten)")
			return true
		}
		op := ops.OpCopy
		if k == "m" {
			op = ops.OpMove
			if dst.drive.ID != v.drive.ID {
				a.setStatus("Moves stay on one drive – press c to copy to the other drive (then remove the original yourself)")
				return true
			}
		}
		to := path.Join(dst.cwd, e.Name())
		if dst.cwd == "" {
			to = e.Name()
		}
		if to == e.Path {
			a.setStatus("That is the same folder")
			return true
		}
		p := ops.Plan{Kind: "panel", Title: fmt.Sprintf("%s %s", map[string]string{ops.OpCopy: "Copy", ops.OpMove: "Move"}[op], e.Name()),
			Steps: []ops.Step{{Op: op, Drive: v.drive.ID, From: e.Path, ToDrive: dst.drive.ID, To: to}}}
		if op == ops.OpMove {
			p.Steps[0].ToDrive = ""
		}
		if err := ops.Save(a.store, &p); err != nil {
			a.setStatus("⚠ " + err.Error())
			return true
		}
		res, err := ops.Apply(a.store, &p, a.roots(), false)
		switch {
		case err != nil:
			a.setStatus("⚠ " + err.Error())
		case res.Waiting > 0:
			a.setStatus("⚠ both drives must be connected")
			_ = ops.Remove(a.store, p.ID)
		case res.Failed > 0:
			a.setStatus("⚠ " + p.Steps[0].Error)
			_ = ops.Remove(a.store, p.ID)
		default:
			a.lastPlan = p.ID
			verb := map[string]string{ops.OpCopy: "Copied (checked)", ops.OpMove: "Moved"}[op]
			a.setStatus(fmt.Sprintf("%s %s → %s:/%s · u undo", verb, e.Name(), dst.drive.Label, dst.cwd))
		}
		a.reloadPanels()
		return true
	case "u":
		if a.lastPlan == "" {
			a.setStatus("Nothing to undo here (older changes: drive-atlas plans / drive-atlas undo)")
			return true
		}
		p, err := ops.Load(a.store, a.lastPlan)
		if err == nil {
			_, err = ops.Undo(a.store, &p, a.roots())
		}
		if err != nil {
			a.setStatus("⚠ " + err.Error())
		} else {
			a.setStatus("Undone: " + p.Title)
			a.lastPlan = ""
		}
		a.reloadPanels()
		return true
	case "=":
		a.compare()
		return true
	}
	return false
}

func (a *app) reloadPanels() {
	for _, v := range []*driveView{a.cur, a.right} {
		if v != nil {
			a.loadView(v)
		}
	}
	for id, v := range a.views {
		if v != a.cur && (a.cur != nil && id == a.cur.drive.ID || a.right != nil && id == a.right.drive.ID) {
			a.loadView(v)
		}
	}
	a.refreshDrives(false)
}

// compare shows what changed between the files selected in the two panels.
func (a *app) compare() {
	if a.cur == nil || a.right == nil {
		return
	}
	ea, okA := a.cur.selected()
	eb, okB := a.right.selected()
	if !okA || !okB || ea.IsDir || eb.IsDir {
		a.setStatus("Select a file in each panel to compare them")
		return
	}
	pa, ok1 := a.absPath(a.cur.drive, ea.Path)
	pb, ok2 := a.absPath(a.right.drive, eb.Path)
	if !ok1 || !ok2 {
		a.setStatus("Both drives must be connected to compare files")
		return
	}
	r, err := diff.Files(pa, pb)
	if err != nil {
		a.setStatus("⚠ " + err.Error())
		return
	}
	a.diffTitle = fmt.Sprintf("%s  (%s → %s)", r.Summary, format.Size(r.SizeA), format.Size(r.SizeB))
	a.diffLines = nil
	switch r.Kind {
	case "text":
		for _, l := range r.Lines {
			style := ""
			switch l.Op {
			case '+':
				style = cGreen
			case '-':
				style = cRed
			case '~':
				style = cDim
			}
			a.diffLines = append(a.diffLines, style+string(rune(l.Op))+" "+l.Text+cReset)
		}
	case "sheet":
		for _, c := range r.Cells {
			a.diffLines = append(a.diffLines, fmt.Sprintf("  %s!%s  %s%q%s → %s%q%s", c.Sheet, c.Ref, cRed, c.Old, cReset, cGreen, c.New, cReset))
		}
	case "image":
		a.diffLines = []string{fmt.Sprintf("  %.0f%% of the picture differs. See the changes marked in red in the window app (Clean up → compare) or with drive-atlas diff --image.", r.Changed*100)}
	}
	a.diffOff = 0
	a.mode = "diff"
}

func (a *app) keyDiff(k string) {
	switch k {
	case term.KeyUp, "k":
		a.diffOff--
	case term.KeyDown, "j":
		a.diffOff++
	case term.KeyPgUp:
		a.diffOff -= a.pageSize()
	case term.KeyPgDn, " ":
		a.diffOff += a.pageSize()
	default:
		a.mode = "browse"
		return
	}
	if a.diffOff > len(a.diffLines)-1 {
		a.diffOff = len(a.diffLines) - 1
	}
	if a.diffOff < 0 {
		a.diffOff = 0
	}
}

func (a *app) renderDiff(w, h int) []string {
	out := []string{cell(" "+a.diffTitle, w, cBold)}
	for i := a.diffOff; i < len(a.diffLines) && len(out) < h; i++ {
		out = append(out, cell(" "+a.diffLines[i], w, ""))
	}
	if len(a.diffLines) == 0 {
		out = append(out, cell("  (nothing to show line by line)", w, cDim))
	}
	return out
}
