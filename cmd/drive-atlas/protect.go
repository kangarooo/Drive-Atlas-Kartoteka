package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/protect"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// targetOf resolves "<drive>:<folder>" to a connected target.
func targetOf(st *catalog.Store, roots ops.Roots, ref string) (protect.Target, error) {
	d, folder, err := driveFolder(st, ref)
	if err != nil {
		return protect.Target{}, err
	}
	root, ok := roots[d.ID]
	if !ok {
		return protect.Target{}, errors.New(d.Label + " is not connected")
	}
	return protect.Target{DriveID: d.ID, Root: root, Folder: folder}, nil
}

func progressLine(tty bool) func(done, total int, name string) {
	return func(done, total int, name string) {
		if tty {
			w, _ := term.Size()
			fmt.Fprintf(os.Stderr, "\r%s\x1b[K", format.Fit(fmt.Sprintf("  %d/%d  %s", done, total, name), w-1))
		}
	}
}

func cmdOffload(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("offload", flag.ContinueOnError)
	var to listFlag
	fs.Var(&to, "to", "target <drive>:<folder> (give it twice: two drives)")
	pattern := fs.String("pattern", "{date:YYYY}/{date:YYYY-MM-DD}", "sub-folders by capture date (\"\" keeps the card's folders)")
	all := fs.Bool("all", false, "all files, not only photos, videos and sound")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || len(to) == 0 {
		return errors.New("usage: drive-atlas offload <card or folder> --to <drive>:<folder> --to <other drive>:<folder>")
	}
	src, err := drives.ExpandPath(pos[0])
	if err != nil {
		return err
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	var ts []protect.Target
	for _, r := range to {
		t, err := targetOf(st, roots, r)
		if err != nil {
			return err
		}
		ts = append(ts, t)
	}
	if len(ts) == 1 {
		fmt.Println(color("Only one target: if that drive fails, these photos are gone. Add a second --to.", "\x1b[33m"))
	}
	tty := term.IsTerminal()
	rep, err := protect.Offload(st, src, ts, protect.OffloadOptions{Pattern: *pattern, All: *all, Progress: progressLine(tty)})
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	for _, f := range rep.Files {
		for i, s := range f.Status {
			if s != "copied" && s != "already there" {
				fmt.Printf("  ✗ %s → %s: %s\n", f.Rel, labelOf(st)(rep.Targets[i].DriveID), s)
			}
		}
	}
	fireHooks(st, "offload-done", map[string]any{"source": rep.Source, "copied": rep.Copied, "present": rep.Present, "failed": rep.Failed,
		"safe": rep.SafeEverywhere() && len(ts) >= 2})
	fmt.Printf("✔ %d copied (%s), %d already safe, %d failed · checked with SHA-256 on every drive\n",
		rep.Copied, format.Size(rep.Bytes), rep.Present, rep.Failed)
	if rep.SafeEverywhere() && len(ts) >= 2 {
		fmt.Println(color("Every file is on both drives and checked: the card can be formatted (in the camera).", "\x1b[32m"))
	} else if rep.Failed > 0 {
		fmt.Println(color("Don't format the card yet: some files are not safely copied.", "\x1b[31m"))
	}
	return nil
}

func cmdBackups(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("backups", flag.ContinueOnError)
	drive := fs.String("drive", "", "only folders on this drive")
	all := fs.Bool("all", false, "also folders that are backed up")
	minFiles := fs.Int("min-files", 5, "skip folders with fewer photos or videos")
	limit := fs.Int("limit", 40, "folders to print (0 = all)")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	ss, err := protect.BackupStatus(st, protect.StatusOptions{DriveID: id, All: *all, MinFiles: *minFiles})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(ss)
	}
	var risk int64
	only := 0
	for i, s := range ss {
		if s.OnlyOn != "backed up" {
			risk += s.Bytes
		}
		if s.OnlyOn == "only here" {
			only++
		}
		if *limit > 0 && i >= *limit {
			continue
		}
		c := "\x1b[31m"
		switch s.OnlyOn {
		case "partly":
			c = "\x1b[33m"
		case "backed up":
			c = "\x1b[32m"
		}
		extra := ""
		if len(s.Others) > 0 {
			extra = " · copies on " + strings.Join(s.Others, ", ")
		}
		if s.OnlyOn == "partly" {
			extra = fmt.Sprintf(" · %d of %d files only here", s.Single, s.Files) + extra
		}
		fmt.Printf("  %s %s:%s  %d files, %s%s\n", color(fmt.Sprintf("%-10s", s.OnlyOn), c), s.Label, displayDir(s.Folder), s.Files, format.Size(s.Bytes), extra)
	}
	if len(ss) == 0 {
		fmt.Println("Every folder of photos and videos is on at least two drives.")
		return nil
	}
	if risk == 0 {
		fmt.Println("\nEvery folder shown is on at least two drives.")
		return nil
	}
	fmt.Printf("\n%d folders exist on only one drive · %s would be lost with one disk\n", only, format.Size(risk))
	fmt.Println("Copy them to a second drive, e.g.:  drive-atlas offload <folder> --to <backup drive>:<folder>")
	return nil
}

func cmdHealth(st *catalog.Store, args []string) error {
	if len(args) > 0 && (args[0] == "check" || args[0] == "speed" || args[0] == "history") {
		return cmdDiskHealth(st, args[0], args[1:])
	}
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	online, matches, err := drives.Connected(st)
	if err != nil {
		return err
	}
	drives.TouchConnected(st, matches)
	devs := map[string]string{}
	for id, v := range online {
		devs[id] = v.Device
	}
	ws := protect.Health(st, protect.HealthOptions{Online: devs})
	if *asJSON {
		return printJSON(ws)
	}
	if !protect.SmartAvailable() {
		fmt.Println(color("Tip: install smartmontools (smartctl) to also read the disks' own health reports.", "\x1b[90m"))
	}
	if len(ws) == 0 {
		fmt.Println("No problems found.")
	}
	defer fmt.Println(color("\nMore: drive-atlas health check <drive> · health speed <drive> · health history <drive>", "\x1b[90m"))
	if len(ws) == 0 {
		return nil
	}
	for _, w := range ws {
		icon := map[string]string{"bad": color("✗", "\x1b[31m"), "warn": color("!", "\x1b[33m"), "info": color("·", "\x1b[90m")}[w.Level]
		fmt.Printf("  %s %-24s %s\n", icon, format.Fit(w.Label, 24), w.Text)
	}
	return nil
}

// backupPassword gets the backup password from $DRIVE_ATLAS_BACKUP_PASSWORD or
// asks for it (twice when making a backup).
func backupPassword(confirm bool) (string, error) {
	if pw := os.Getenv("DRIVE_ATLAS_BACKUP_PASSWORD"); pw != "" {
		return pw, nil
	}
	pw, err := term.ReadPassword("Backup password: ")
	if err != nil {
		return "", fmt.Errorf("%w (or set DRIVE_ATLAS_BACKUP_PASSWORD)", err)
	}
	if confirm {
		again, err := term.ReadPassword("Again, to be sure: ")
		if err != nil {
			return "", err
		}
		if again != pw {
			return "", errors.New("the two passwords differ")
		}
		fmt.Println(color("Keep this password somewhere safe (not only on this computer): without it the backup can't be opened.", "\x1b[33m"))
	}
	return pw, nil
}
