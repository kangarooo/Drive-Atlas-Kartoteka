package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/cull"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/folderstore"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/lrcat"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

// parseRating reads "0"–"5", "x"/"reject" (-1) or "-" (no change).
func parseRating(s string) (*int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", "-":
		return nil, nil
	case "x", "reject", "rejected":
		n := -1
		return &n, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "*"))
	if err != nil || n < 0 || n > 5 {
		return nil, errors.New("rating: 0–5 stars, or x to reject")
	}
	return &n, nil
}

func cmdRate(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("rate", flag.ContinueOnError)
	label := fs.String("label", "\x00", "colour label: red, yellow, green, blue, purple, or none")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return errors.New("usage: drive-atlas rate <drive>:<photo> <0-5|x> [--label green]")
	}
	var rating *int
	if len(pos) == 2 {
		if rating, err = parseRating(pos[1]); err != nil {
			return err
		}
	}
	var lb *string
	if *label != "\x00" {
		v := *label
		if strings.EqualFold(v, "none") {
			v = ""
		}
		lb = &v
	}
	if rating == nil && lb == nil {
		return errors.New("give a rating (0–5, x) and/or --label")
	}
	d, p, err := driveFolder(st, pos[0])
	if err != nil {
		return err
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	res, err := cull.Set(st, d.ID, p, roots[d.ID], cull.NewSession(), cull.Change{Rating: rating, Label: lb})
	if err != nil {
		return err
	}
	stars := map[int]string{-1: "rejected", 0: "no stars"}[res.Rating]
	if res.Rating > 0 {
		stars = strings.Repeat("★", res.Rating)
	}
	fmt.Printf("%s: %s", p, stars)
	if res.Label != "" {
		fmt.Printf(" · %s", res.Label)
	}
	if res.Written {
		fmt.Printf(" · saved in %s\n", res.Sidecar)
	} else {
		fmt.Printf(" · the drive is unplugged: written to the XMP sidecar when it is connected (drive-atlas cull sync)\n")
	}
	return nil
}

func cmdCull(st *catalog.Store, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: drive-atlas cull sync · drive-atlas cull sessions · drive-atlas cull undo [session]\nRate in the window app (Browse → Cull) or with drive-atlas rate")
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	switch args[0] {
	case "sync":
		r, err := cull.Sync(st, roots)
		if err != nil {
			return err
		}
		for _, e := range r.Errors {
			fmt.Println("  ✗ " + e)
		}
		fmt.Printf("✔ %d sidecars written · %d wait for their drive · %d failed\n", r.Written, r.Waiting, r.Failed)
	case "sessions":
		ss, err := cull.Sessions(st)
		if err != nil {
			return err
		}
		if len(ss) == 0 {
			fmt.Println("No ratings changed yet.")
		}
		for _, s := range ss {
			fmt.Printf("  %s  %s – %s  %d changes%s\n", s.ID, s.Start.Format("2006-01-02 15:04"), s.End.Format("15:04"), s.Changes,
				map[bool]string{true: fmt.Sprintf(", %d undone", s.Undone), false: ""}[s.Undone > 0])
		}
	case "undo":
		ss, err := cull.Sessions(st)
		if err != nil {
			return err
		}
		id := ""
		if len(args) > 1 {
			id = args[1]
		} else if len(ss) > 0 {
			id = ss[0].ID
		}
		if id == "" {
			return errors.New("nothing to undo")
		}
		r, err := cull.Undo(st, id, roots)
		if err != nil {
			return err
		}
		fmt.Printf("✔ %d changes of session %s undone", r.Undone, id)
		if r.Waiting > 0 {
			fmt.Printf(" · %d wait for their drive (run again when it is connected)", r.Waiting)
		}
		fmt.Println()
	default:
		return fmt.Errorf("unknown: %s", args[0])
	}
	return nil
}

func cmdLightroom(st *catalog.Store, args []string) error {
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	ks, err := lrcat.Refresh(st, roots)
	if err != nil {
		return err
	}
	if len(ks) == 0 {
		fmt.Println("No Lightroom catalogs (.lrcat) found on the catalogued drives.")
		return nil
	}
	label := labelOf(st)
	for _, k := range ks {
		fmt.Printf("%s:%s  read %s\n", color(k.Label, "\x1b[1m"), k.Path, k.Read.Format("2006-01-02 15:04"))
		if k.Error != "" {
			fmt.Println("  ✗ " + k.Error)
			continue
		}
		per := map[string]int{}
		for _, f := range k.Folders {
			per[f.DriveID]++
		}
		for id, n := range per {
			fmt.Printf("  manages %d folders on %s\n", n, label(id))
		}
		if len(k.Unmapped) > 0 {
			fmt.Printf("  %d folders on drives not in Drive Atlas, e.g. %s\n", len(k.Unmapped), k.Unmapped[0])
		}
	}
	fmt.Println("\nPlans that would move these folders outside Lightroom are stopped (drive-atlas apply --force to do it anyway).")
	return nil
}

func cmdFolderStore(st *catalog.Store, args []string) error {
	if len(args) == 0 || args[0] != "write" {
		return errors.New("usage: drive-atlas folder-store write <drive>:<folder> [-r]\n(scans read the stores; files changed since are reported)")
	}
	fs := flag.NewFlagSet("folder-store", flag.ContinueOnError)
	rec := fs.Bool("r", false, "also sub-folders")
	pos, err := parseFlags(fs, args[1:])
	if err != nil || len(pos) != 1 {
		return errors.New("usage: drive-atlas folder-store write <drive>:<folder> [-r]")
	}
	d, folder, err := driveFolder(st, pos[0])
	if err != nil {
		return err
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	root, ok := roots[d.ID]
	if !ok {
		return errors.New(d.Label + " is not connected")
	}
	res, err := folderstore.Write(st, d.ID, root, folder, *rec)
	if err != nil {
		return err
	}
	fmt.Printf("✔ %s written in %d folders (%d files). It travels with the folder; scans read it.\n", folderstore.Name, res.Folders, res.Files)
	return nil
}
