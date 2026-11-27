package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/organize"
)

type setFlag map[string]string

func (s setFlag) String() string { return "" }
func (s setFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return errors.New("use --set name=value")
	}
	s[strings.TrimSpace(k)] = val
	return nil
}

const templateHelp = `Fields: {name} {ext} {date:YYYY-MM-DD} (capture date, else modified; YYYY YY MM DD hh mm ss)
        {seq} {seq:4} (number in date order) {folder} {parent} {camera} {drive}
        {anything} with --set anything=value, e.g. --set client=Smith`

// showPlan prints a plan's steps and saves it.
func showPlan(st *catalog.Store, p ops.Plan, save bool, limit int) error {
	if len(p.Steps) == 0 {
		fmt.Println("Nothing to do: every file already has that name or place.")
		return nil
	}
	label := labelOf(st)
	for i, s := range p.Steps {
		if limit > 0 && i >= limit {
			fmt.Printf("… %d more steps\n", len(p.Steps)-i)
			break
		}
		fmt.Println("  " + ops.Describe(s, label))
	}
	if !save {
		fmt.Printf("\nPreview only (%d steps). Add --plan to save it as a plan you can apply and undo.\n", len(p.Steps))
		return nil
	}
	return savePlans(st, []ops.Plan{p})
}

func organizeFlags(name string) (*flag.FlagSet, *bool, *string, setFlag, *bool, *int) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	rec := fs.Bool("r", false, "also files in sub-folders")
	filter := fs.String("only", "", "only files matching these search words, e.g. \"type:photo\" or \"ext:jpg,cr2\"")
	vars := setFlag{}
	fs.Var(vars, "set", "value for a custom field, e.g. --set client=Smith (repeatable)")
	save := fs.Bool("plan", false, "save as a plan (otherwise only a preview)")
	limit := fs.Int("limit", 40, "steps to print (0 = all)")
	return fs, rec, filter, vars, save, limit
}

func driveFolder(st *catalog.Store, ref string) (catalog.Drive, string, error) {
	dref, folder := splitRef(ref)
	d, err := st.FindDrive(dref)
	return d, folder, err
}

func cmdRename(st *catalog.Store, args []string) error {
	fs, rec, filter, vars, save, limit := organizeFlags("rename")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: drive-atlas rename-files <drive>:<folder> \"<template>\" [--set client=Smith] [-r] [--only type:photo] [--plan]\n" + templateHelp)
	}
	d, folder, err := driveFolder(st, pos[0])
	if err != nil {
		return err
	}
	p, err := organize.RenamePlan(st, d.ID, folder, pos[1], organize.Options{Recursive: *rec, Filter: *filter, Vars: vars})
	if err != nil {
		return err
	}
	return showPlan(st, p, *save, *limit)
}

func cmdSort(st *catalog.Store, args []string) error {
	fs, rec, filter, vars, save, limit := organizeFlags("sort")
	fromRoot := fs.Bool("to-root", false, "build the new folders from the drive root")
	inParent := fs.Bool("in-parent", false, "build the new folders next to the folder (in its parent) instead of inside it")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) < 1 || len(pos) > 2 {
		return errors.New("usage: drive-atlas sort <drive>:<folder> [\"{date:YYYY}/{date:YYYY-MM-DD}\"] [-r] [--to-root] [--plan]\n" + templateHelp)
	}
	pattern := "{date:YYYY}/{date:YYYY-MM-DD}"
	if len(pos) == 2 {
		pattern = pos[1]
	}
	d, folder, err := driveFolder(st, pos[0])
	if err != nil {
		return err
	}
	where := organize.InFolder
	if *inParent {
		where = organize.InParent
	}
	if *fromRoot {
		where = organize.InRoot
	}
	p, err := organize.SortPlan(st, d.ID, folder, pattern, where, organize.Options{Recursive: *rec, Filter: *filter, Vars: vars})
	if err != nil {
		return err
	}
	return showPlan(st, p, *save, *limit)
}

func cmdOrganize(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("organize", flag.ContinueOnError)
	drive := fs.String("drive", "", "only this drive")
	minDays := fs.Int("min-days", 3, "flag folders with photos from at least this many days")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	fsx, err := organize.Messy(st, organize.SuggestOptions{Online: onlineSet(st), DriveID: id, MinDays: *minDays})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(fsx)
	}
	if len(fsx) == 0 {
		fmt.Println("No folders that need sorting found.")
		return nil
	}
	for i, f := range fsx {
		fmt.Printf("%s %s %s:%s  %d files · %s\n", color(fmt.Sprintf("%3d.", i+1), "\x1b[90m"), dot(f.Online), f.Label,
			color(displayDir(f.Folder), "\x1b[1m"), f.Files, f.Reason)
		flagIn := ""
		if f.Where == organize.InParent {
			flagIn = " --in-parent"
		}
		fmt.Printf("      e.g.  drive-atlas sort \"%s:%s\" \"%s\"%s --plan   →  %s\n", f.Label, f.Folder, f.Pattern, flagIn, f.Example)
	}
	fmt.Println("\nRename files too:  drive-atlas rename-files <drive>:<folder> \"{date:YYYYMMDD}_{client}_{seq:4}\" --set client=Smith")
	return nil
}

func displayDir(f string) string {
	if f == "" {
		return "/"
	}
	return f
}
