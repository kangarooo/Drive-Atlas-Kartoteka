package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/protect"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/publish"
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
		return errors.New("usage: kart offload <card or folder> --to <drive>:<folder> --to <other drive>:<folder>")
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
	fmt.Println("Copy them to a second drive, e.g.:  kart offload <folder> --to <backup drive>:<folder>")
	return nil
}

func cmdHealth(st *catalog.Store, args []string) error {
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
		return nil
	}
	for _, w := range ws {
		icon := map[string]string{"bad": color("✗", "\x1b[31m"), "warn": color("!", "\x1b[33m"), "info": color("·", "\x1b[90m")}[w.Level]
		fmt.Printf("  %s %-24s %s\n", icon, format.Fit(w.Label, 24), w.Text)
	}
	return nil
}

func cmdReinstall(st *catalog.Store, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: kart reinstall check · kart reinstall backup --to <drive>:<folder> · kart reinstall restore <backup folder>")
	}
	home, err := drives.HomeDir()
	if err != nil {
		return err
	}
	switch args[0] {
	case "restore":
		if len(args) != 2 {
			return errors.New("usage: kart reinstall restore <backup folder (with manifest.json) or .kartbak file>")
		}
		dir, err := drives.ExpandPath(args[1])
		if err != nil {
			return err
		}
		tty := term.IsTerminal()
		var res protect.RestoreResult
		if strings.HasSuffix(strings.ToLower(dir), ".kartbak") {
			pw, err := backupPassword(false)
			if err != nil {
				return err
			}
			res, err = protect.RestoreEncrypted(dir, home, pw, progressLine(tty))
			if tty {
				fmt.Fprint(os.Stderr, "\r\x1b[K")
			}
			if err != nil {
				return err
			}
			for _, e := range res.Errors {
				fmt.Println("  ✗ " + e)
			}
			fmt.Printf("✔ %d restored, %d already there, %d left alone (a different file was there), %d failed\n", res.Restored, res.Present, res.Kept, res.Failed)
			fmt.Println("The checklist and program list are in your home folder as \"Drive Atlas restore – …\".")
			return nil
		}
		res, err = protect.Restore(dir, home, progressLine(tty))
		if tty {
			fmt.Fprint(os.Stderr, "\r\x1b[K")
		}
		if err != nil {
			return err
		}
		for _, e := range res.Errors {
			fmt.Println("  ✗ " + e)
		}
		fmt.Printf("✔ %d restored, %d already there, %d left alone (a different file was there), %d failed\n", res.Restored, res.Present, res.Kept, res.Failed)
		fmt.Println("See CHECKLIST.txt and INSTALLED-PROGRAMS.txt in the backup folder for what to set up by hand.")
		return nil
	case "check", "backup":
	default:
		return fmt.Errorf("unknown step %q: check, backup or restore", args[0])
	}
	hd, ok := protect.HomeEntry(st, home)
	if !ok {
		return errors.New("your home folder isn't catalogued yet: run  kart add ~  first (this takes a while once)")
	}
	u, err := protect.OnlyHere(st, hd)
	if err != nil {
		return err
	}
	if args[0] == "check" {
		fmt.Printf("Only on this computer (no other catalogued drive has them): %d files, %s\n", u.Files, format.Size(u.Bytes))
		fmt.Printf("Left out as rebuildable (caches, downloads of tools…): %s · catalog of the home folder from %s\n\n", format.Size(u.Skipped), format.Ago(u.Scanned))
		for i, g := range u.Groups {
			if i >= 20 {
				fmt.Printf("  … %d more folders\n", len(u.Groups)-i)
				break
			}
			fmt.Printf("  %-36s %6d files  %s\n", format.Fit(g.Folder, 36), g.Files, format.Size(g.Bytes))
		}
		fmt.Println("\nAlso check:")
		for _, p := range u.Places {
			if p.Found {
				fmt.Printf("  [ ] %s (~/%s)%s\n", p.Name, p.Path, map[bool]string{true: " – " + p.Advice, false: ""}[p.Advice != ""])
			}
		}
		for _, k := range u.KeyFiles {
			fmt.Printf("  [ ] key file ~/%s\n", k)
		}
		fmt.Println("\nBack it up:  kart reinstall backup --to <drive>:<folder>   (rescan first: kart scan " + fmt.Sprintf("%q", hd.Label) + ")")
		return nil
	}
	fs := flag.NewFlagSet("reinstall backup", flag.ContinueOnError)
	to := fs.String("to", "", "where: <drive>:<folder> on another drive")
	encrypt := fs.Bool("encrypt", false, "one encrypted file (password) instead of plain copies")
	remote := fs.String("rclone", "", "encrypt and upload to online storage, e.g. b2:backups (rclone remote)")
	if _, err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if *to == "" && *remote == "" {
		return errors.New("usage: kart reinstall backup --to <drive>:<folder> [--encrypt]   ·   kart reinstall backup --rclone <remote>:<path>")
	}
	if *encrypt || *remote != "" {
		return reinstallEncrypted(st, u, hd.ID, *to, *remote)
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	t, err := targetOf(st, roots, *to)
	if err != nil {
		return err
	}
	if t.DriveID == hd.ID {
		return errors.New("choose another drive: a backup on the computer's own disk is lost with the reinstall")
	}
	tty := term.IsTerminal()
	res, err := protect.BackupUnique(st, u, t, progressLine(tty))
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	for i, e := range res.Errors {
		if i >= 20 {
			fmt.Printf("  … %d more\n", len(res.Errors)-i)
			break
		}
		fmt.Println("  ✗ " + e)
	}
	fmt.Printf("✔ %d files copied (%s), %d already there, %d failed → %s\n", res.Copied, format.Size(res.Bytes), res.Present, res.Failed, res.Folder)
	fmt.Println("Read CHECKLIST.txt there before you reinstall. Restore with:  kart reinstall restore \"" + res.Folder + "\"")
	return nil
}

// backupPassword gets the backup password from $KART_BACKUP_PASSWORD or
// asks for it (twice when making a backup).
func backupPassword(confirm bool) (string, error) {
	if pw := os.Getenv("KART_BACKUP_PASSWORD"); pw != "" {
		return pw, nil
	}
	pw, err := term.ReadPassword("Backup password: ")
	if err != nil {
		return "", fmt.Errorf("%w (or set KART_BACKUP_PASSWORD)", err)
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

// reinstallEncrypted writes an encrypted backup to a drive or, with an rclone
// remote, to a local cache first and then uploads it.
func reinstallEncrypted(st *catalog.Store, u protect.Unique, homeID, to, remote string) error {
	var dir string
	if to != "" {
		roots, err := ops.ConnectedRoots(st)
		if err != nil {
			return err
		}
		t, err := targetOf(st, roots, to)
		if err != nil {
			return err
		}
		if t.DriveID == homeID && remote == "" {
			return errors.New("choose another drive: a backup on the computer's own disk is lost with the reinstall")
		}
		dir = filepath.Join(t.Root, filepath.FromSlash(t.Folder))
	} else {
		if _, ok := publish.RcloneAvailable(); !ok {
			return errors.New("rclone is not installed: get it from https://rclone.org/downloads/ and run `rclone config` once")
		}
		cache, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(cache, "drive-atlas", "outgoing")
	}
	pw, err := backupPassword(true)
	if err != nil {
		return err
	}
	tty := term.IsTerminal()
	res, err := protect.BackupEncrypted(u, dir, pw, progressLine(tty))
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	for _, e := range res.Errors {
		fmt.Println("  ✗ " + e)
	}
	fmt.Printf("✔ %d files (%s) encrypted into %s · %d failed\n", res.Files, format.Size(res.Bytes), res.File, res.Failed)
	if remote == "" {
		fmt.Println("Restore after reinstalling:  kart reinstall restore \"" + res.File + "\"")
		return nil
	}
	fmt.Println("Uploading with rclone to " + remote + " …")
	if err := publish.Rclone(res.File, remote, os.Stdout); err != nil {
		return fmt.Errorf("upload failed (the encrypted file is still at %s): %w", res.File, err)
	}
	if to == "" {
		_ = os.Remove(res.File)
	}
	fmt.Println("✔ Uploaded. After reinstalling, download it (rclone copy " + remote + "/" + filepath.Base(res.File) + " .) and run: kart reinstall restore <file>")
	return nil
}
