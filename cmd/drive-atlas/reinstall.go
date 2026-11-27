package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/protect"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/publish"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
)

const reinstallUsage = `usage:
  drive-atlas reinstall check [--all]
  drive-atlas reinstall backup --to <drive>:<folder> [--all] [--format folder|tar|tar.gz|tar.zst|tar.bz2|encrypted]
  drive-atlas reinstall backup --rclone <remote>:<path> [--all]  (encrypted, then uploaded)
  drive-atlas reinstall apps [--all] [--system] [--json|--csv|--script]   installed programs, containers, VMs: when installed, size, ✓ whether their settings are saved, commands to install them again
  drive-atlas reinstall restore <backup folder or file> [--only Documents,.ssh] [--to <folder>] [--accept-edited]`

func cmdReinstall(st *catalog.Store, args []string) error {
	if len(args) == 0 {
		return errors.New(reinstallUsage)
	}
	home, err := drives.HomeDir()
	if err != nil {
		return err
	}
	switch args[0] {
	case "restore":
		return reinstallRestore(st, home, args[1:])
	case "check", "backup", "apps":
	default:
		return fmt.Errorf("unknown step %q\n%s", args[0], reinstallUsage)
	}
	fs := flag.NewFlagSet("reinstall "+args[0], flag.ContinueOnError)
	all := fs.Bool("all", false, "all user files (caches excepted), not only those no other drive has")
	to := fs.String("to", "", "where: <drive>:<folder> on another drive")
	fmtName := fs.String("format", "folder", "folder (plain copies), tar, tar.gz, tar.zst, tar.bz2 or encrypted (encrypted)")
	encrypt := fs.Bool("encrypt", false, "same as --format encrypted")
	asJSON := fs.Bool("json", false, "apps: print JSON")
	asCSV := fs.Bool("csv", false, "apps: print CSV (spreadsheet)")
	withSystem := fs.Bool("system", false, "apps: also list system programs, libraries and runtimes")
	script := fs.Bool("script", false, "apps: print reinstall-apps.sh (and save-before-reinstall.sh) instead")
	remote := fs.String("rclone", "", "upload to online storage, e.g. b2:backups (encrypted unless --format says otherwise)")
	if _, err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	hd, ok := protect.HomeEntry(st, home)
	if !ok {
		return errors.New("your home folder isn't catalogued yet: run  drive-atlas add ~  first (this takes a while once)")
	}
	u, err := protect.Select(st, hd, protect.SelectOptions{All: *all})
	if err != nil {
		return err
	}
	if args[0] == "check" {
		printCheck(u, hd)
		return nil
	}
	fmt.Fprintln(os.Stderr, "Listing installed programs…")
	u = protect.WithApps(st, u, apps.List(), "")
	if args[0] == "apps" {
		switch {
		case *script:
			before, after := apps.Scripts(u.Apps)
			if before != "" {
				fmt.Println("# ===== save-before-reinstall.sh =====")
				fmt.Print(before)
				fmt.Println()
			}
			fmt.Println("# ===== reinstall-apps.sh =====")
			fmt.Print(after)
		case *asJSON:
			b, _ := json.MarshalIndent(u.Apps, "", "  ")
			fmt.Println(string(b))
		case *asCSV:
			fmt.Print(protect.AppsCSV(u.Apps))
		default:
			fmt.Print(protect.AppsText(u.Apps, *withSystem))
			if !*all {
				fmt.Println("Checkmarks are for the smallest backup (only what no other drive has); add --all for a backup of all your files.")
			}
		}
		return nil
	}
	if *to == "" && *remote == "" {
		return errors.New(reinstallUsage)
	}
	f := *fmtName
	if *encrypt || (*remote != "" && f == "folder") {
		f = protect.FormatVault
	}
	if f == "folder" {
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
		printErrors(res.Errors)
		fmt.Printf("✔ %d files copied (%s), %d already there, %d failed → %s\n", res.Copied, format.Size(res.Bytes), res.Present, res.Failed, res.Folder)
		fmt.Println("Plain copies: you can open them in any file manager. Read CHECKLIST.txt there before you reinstall.")
		fmt.Println("Restore with:  drive-atlas reinstall restore \"" + res.Folder + "\"")
		return nil
	}
	return reinstallArchive(st, u, hd.ID, *to, *remote, f)
}

func printErrors(errs []string) {
	for i, e := range errs {
		if i >= 20 {
			fmt.Printf("  … %d more\n", len(errs)-i)
			break
		}
		fmt.Println("  ✗ " + e)
	}
}

func printCheck(u protect.Unique, hd catalog.Drive) {
	what := "Only on this computer (no other catalogued drive has them)"
	if u.All {
		what = "Your files on this computer"
	}
	fmt.Println(color("Before you reinstall", "\x1b[1m"))
	for _, e := range u.Education {
		fmt.Println("  • " + e)
	}
	fmt.Printf("\n%s: %d files, %s\n", color(what, "\x1b[1m"), u.Files, format.Size(u.Bytes))
	fmt.Printf("Left out: %s of caches", format.Size(u.Skipped))
	if !u.All {
		fmt.Printf(" · %s that other drives already have (add --all to take everything)", format.Size(u.Elsewhere))
	}
	fmt.Printf(" · home folder catalog from %s\n\n", format.Ago(u.Scanned))
	fmt.Println(color("How much to back up", "\x1b[1m"))
	fmt.Print(protect.ChoicesText(u.Choices))
	fmt.Println("  → = suggested. Whole disk = an image (drive-atlas image); main folders = --all; smallest = the default.")
	fmt.Println("  See each program and whether its data is saved:  drive-atlas reinstall apps")
	if n := len(u.System); n > 0 {
		root := 0
		for _, f := range u.System {
			if !f.Readable {
				root++
			}
		}
		fmt.Printf("\n%s: %d files from /etc (software sources, fstab, services, settings you changed) are copied to system-config/", color("System settings", "\x1b[1m"), n)
		if root > 0 {
			fmt.Printf("; %d only root can read – the backup gets copy-system-settings-with-sudo.sh", root)
		}
		fmt.Println()
	}
	fmt.Println()
	for i, g := range u.Groups {
		if i >= 15 {
			fmt.Printf("  … %d more folders\n", len(u.Groups)-i)
			break
		}
		fmt.Printf("  %-36s %6d files  %s\n", format.Fit(g.Folder, 36), g.Files, format.Size(g.Bytes))
	}
	cats := map[string]string{}
	for _, c := range protect.Categories {
		cats[c.ID] = c.Name
	}
	fmt.Println(color("\nWhere programs keep your data on this computer", "\x1b[1m") + " (included in the backup unless marked)")
	byCat := map[string][]protect.FoundLocation{}
	for _, l := range u.Locations {
		byCat[l.Category] = append(byCat[l.Category], l)
	}
	for _, c := range protect.Categories {
		ls := byCat[c.ID]
		if len(ls) == 0 {
			continue
		}
		fmt.Println("  " + c.Name)
		for _, l := range ls {
			mark := "✔"
			if l.Outside {
				mark = color("copy by hand:", "\x1b[33m")
			}
			fmt.Printf("    %s %s – %s", mark, l.Name, strings.Join(l.Paths, ", "))
			if !l.Outside {
				fmt.Printf(" (%s)", format.Size(l.Bytes))
			}
			if l.Advice != "" {
				fmt.Printf("\n        %s", color(l.Advice, "\x1b[90m"))
			}
			fmt.Println()
		}
	}
	fmt.Println(color("\nApp data folders", "\x1b[1m") + " – programs not listed above may keep data here too:")
	for _, a := range u.AppData {
		if len(a.Folders) == 0 {
			continue
		}
		fmt.Printf("  ~/%s – %s\n", a.Path, a.Note)
		for i, f := range a.Folders {
			if i >= 12 {
				fmt.Printf("      … %d more\n", len(a.Folders)-i)
				break
			}
			fmt.Printf("      %-34s %s\n", format.Fit(f.Name, 34), format.Size(f.Bytes))
		}
	}
	if len(u.DotFiles) > 0 {
		var names []string
		for _, d := range u.DotFiles {
			names = append(names, d.Name)
		}
		fmt.Println(color("\nSettings files (dotfiles)", "\x1b[1m") + ": " + strings.Join(names, " "))
	}
	for _, k := range u.KeyFiles {
		fmt.Printf("  key file: ~/%s\n", k)
	}
	fmt.Println(color("\nBack it up", "\x1b[1m"))
	for _, f := range protect.Formats {
		fmt.Printf("  --format %-8s %s\n", f.ID, f.Note)
	}
	fmt.Println("  drive-atlas reinstall backup --to <drive>:<folder> [--format …] [--all]   ·   online: --rclone <remote>:<path>")
	fmt.Printf("  (rescan the home folder first for an up-to-date list: drive-atlas scan %q)\n", hd.Label)
}

// reinstallArchive writes a single-file backup to a drive or, with an
// rclone remote, to a local cache first and then uploads it.
func reinstallArchive(st *catalog.Store, u protect.Unique, homeID, to, remote, fmtName string) error {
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
		if fmtName != protect.FormatVault {
			fmt.Println(color("Not encrypted: whoever can read your online storage can read this backup.", "\x1b[33m"))
		}
	}
	pw := ""
	if fmtName == protect.FormatVault {
		var err error
		if pw, err = backupPassword(true); err != nil {
			return err
		}
	}
	tty := term.IsTerminal()
	res, err := protect.BackupArchive(u, dir, fmtName, pw, progressLine(tty))
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	printErrors(res.Errors)
	fmt.Printf("✔ %d files (%s) into %s · %d failed\n", res.Files, format.Size(res.Bytes), res.File, res.Failed)
	if remote == "" {
		fmt.Println("Look inside:  drive-atlas backup ls \"" + res.File + "\"   ·   restore after reinstalling:  drive-atlas reinstall restore \"" + res.File + "\"")
		return nil
	}
	fmt.Println("Uploading with rclone to " + remote + " …")
	if err := publish.Rclone(res.File, remote, os.Stdout); err != nil {
		return fmt.Errorf("upload failed (the backup file is still at %s): %w", res.File, err)
	}
	if to == "" {
		_ = os.Remove(res.File)
	}
	fmt.Println("✔ Uploaded. After reinstalling, download it (rclone copy " + remote + "/" + filepath.Base(res.File) + " .) and run: drive-atlas reinstall restore <file>")
	return nil
}

func reinstallRestore(st *catalog.Store, home string, args []string) error {
	fs := flag.NewFlagSet("reinstall restore", flag.ContinueOnError)
	only := fs.String("only", "", "restore only these folders or files, comma separated (e.g. Documents,.ssh)")
	to := fs.String("to", "", "restore into this folder instead of your home folder")
	accept := fs.Bool("accept-edited", false, "plain-folder backups: also restore copies changed since the backup")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New(reinstallUsage)
	}
	src, err := drives.ExpandPath(pos[0])
	if err != nil {
		return err
	}
	opt := protect.RestoreOptions{AcceptEdited: *accept, Progress: progressLine(term.IsTerminal())}
	if *only != "" {
		opt.Only = strings.Split(*only, ",")
	}
	if *to != "" {
		if opt.To, err = drives.ExpandPath(*to); err != nil {
			return err
		}
	}
	res, err := protect.RestoreAny(src, home, opt)
	if errors.Is(err, protect.ErrNeedPassword) {
		pw, perr := backupPassword(false)
		if perr != nil {
			return perr
		}
		opt.Password = pw
		res, err = protect.RestoreAny(src, home, opt)
	}
	if term.IsTerminal() {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	printErrors(res.Errors)
	fmt.Printf("✔ %d restored, %d already there, %d left alone (a different file was there), %d failed\n", res.Restored, res.Present, res.Kept, res.Failed)
	if res.Edited > 0 && !*accept {
		fmt.Printf("  %d copies were changed in the backup since it was made. If you edited them on purpose, run again with --accept-edited.\n", res.Edited)
	}
	return nil
}

// ---------- backup explorer ----------

func cmdBackup(st *catalog.Store, args []string) error {
	if len(args) < 2 || args[0] != "ls" && args[0] != "show" {
		return errors.New("usage: drive-atlas backup ls <backup> [folder] · drive-atlas backup show <backup>   (backups made by drive-atlas reinstall backup)")
	}
	src, err := drives.ExpandPath(args[1])
	if err != nil {
		return err
	}
	info, err := protect.Inspect(src, os.Getenv("DRIVE_ATLAS_BACKUP_PASSWORD"))
	if errors.Is(err, protect.ErrNeedPassword) {
		pw, perr := backupPassword(false)
		if perr != nil {
			return perr
		}
		info, err = protect.Inspect(src, pw)
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s  ·  %s backup of %s (%s) made %s  ·  %d files, %s\n\n", color(filepath.Base(src), "\x1b[1m"), info.Format, info.Host,
		info.OldHome, info.Made.Format("2006-01-02 15:04"), len(info.Files), format.Size(info.Bytes))
	if args[0] == "show" {
		fmt.Println(info.Checklist)
		return nil
	}
	dir := ""
	if len(args) > 2 {
		dir = strings.Trim(args[2], "/")
	}
	type agg struct {
		files int
		bytes int64
		mtime int64
		edit  bool
	}
	items := map[string]*agg{}
	isDir := map[string]bool{}
	for _, f := range info.Files {
		rel := f.Path
		if dir != "" {
			if !strings.HasPrefix(rel, dir+"/") {
				continue
			}
			rel = strings.TrimPrefix(rel, dir+"/")
		}
		name, rest, sub := strings.Cut(rel, "/")
		a := items[name]
		if a == nil {
			a = &agg{}
			items[name] = a
		}
		isDir[name] = isDir[name] || sub && rest != ""
		a.files++
		a.bytes += f.Size
		a.edit = a.edit || f.Edited
		if f.ModTime > a.mtime {
			a.mtime = f.ModTime
		}
	}
	names := make([]string, 0, len(items))
	for n := range items {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if isDir[names[i]] != isDir[names[j]] {
			return isDir[names[i]]
		}
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	for _, n := range names {
		a := items[n]
		label := n
		if isDir[n] {
			label = color(n+"/", "\x1b[36m") + fmt.Sprintf("  (%d files)", a.files)
		}
		edited := ""
		if a.edit {
			edited = color("  changed since the backup", "\x1b[33m")
		}
		fmt.Printf("  %10s  %s  %s%s\n", format.Size(a.bytes), time.Unix(a.mtime, 0).Format("2006-01-02"), label, edited)
	}
	if len(names) == 0 {
		fmt.Println("  (nothing here)")
	}
	where := "your home folder"
	fmt.Printf("\nRestore a part:  drive-atlas reinstall restore \"%s\" --only %q   (into %s; files already there are left alone)\n", src, path.Join(dir, "<name>"), where)
	return nil
}

// ---------- disk images ----------

func cmdImage(st *catalog.Store, args []string) error {
	usage := errors.New(`usage:
  drive-atlas image mount <file.img|.dd>  open a disk image read-only; its partitions appear as drives
  drive-atlas image unmount <device>  close it again (device as printed by mount)
  drive-atlas image unpack <file.img.gz|.bz2|.zst> [--to <folder>]
  drive-atlas image homes <mounted volume>  user folders found on an old disk or image
  drive-atlas image import <old home folder> [--only Documents,.ssh] [--dry-run]
                                          copy what's missing into your home folder (never overwrites)`)
	if len(args) < 2 {
		return usage
	}
	switch args[0] {
	case "mount":
		m, err := protect.MountImage(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("✔ %s opened read-only as %s\n", filepath.Base(m.Image), m.Device)
		for _, v := range m.Volumes {
			fmt.Println("  partition mounted at " + v)
			for _, h := range protect.FindHomes(v) {
				fmt.Printf("    user folder: %s (%s)  →  drive-atlas image import %q --dry-run\n", h.User, h.OS, h.Path)
			}
		}
		fmt.Println("Browse or catalogue it like any drive (drive-atlas drives, drive-atlas add <mount>). Close it with:  drive-atlas image unmount " + m.Device)
		return nil
	case "unmount", "umount":
		if err := protect.UnmountImage(protect.Mounted{Device: args[1], Image: args[1]}); err != nil {
			return err
		}
		fmt.Println("✔ closed")
		return nil
	case "unpack":
		fs := flag.NewFlagSet("image unpack", flag.ContinueOnError)
		to := fs.String("to", "", "folder for the unpacked image (default: next to it)")
		pos, err := parseFlags(fs, args[1:])
		if err != nil || len(pos) != 1 {
			return usage
		}
		dir := *to
		if dir == "" {
			dir = filepath.Dir(pos[0])
		}
		out, err := protect.Unpack(pos[0], dir)
		if err != nil {
			return err
		}
		fmt.Println("✔ unpacked to " + out + " – open it with: drive-atlas image mount \"" + out + "\"")
		return nil
	case "homes":
		hs := protect.FindHomes(args[1])
		if len(hs) == 0 {
			fmt.Println("No user folders found there (expected Users/<name> or home/<name>).")
		}
		for _, h := range hs {
			fmt.Printf("  %s (%s): %s\n", h.User, h.OS, h.Path)
		}
		return nil
	case "import":
		fs := flag.NewFlagSet("image import", flag.ContinueOnError)
		only := fs.String("only", "", "only these folders, comma separated")
		dry := fs.Bool("dry-run", false, "show what would be copied")
		to := fs.String("to", "", "into this folder instead of your home folder")
		pos, err := parseFlags(fs, args[1:])
		if err != nil || len(pos) != 1 {
			return usage
		}
		dst, err := drives.HomeDir()
		if err != nil {
			return err
		}
		if *to != "" {
			if dst, err = drives.ExpandPath(*to); err != nil {
				return err
			}
		}
		var o []string
		if *only != "" {
			o = strings.Split(*only, ",")
		}
		res, err := protect.ImportHome(pos[0], dst, o, *dry, progressLine(term.IsTerminal()))
		if term.IsTerminal() {
			fmt.Fprint(os.Stderr, "\r\x1b[K")
		}
		if err != nil {
			return err
		}
		printErrors(res.Errors)
		verb := "copied"
		if *dry {
			verb = "would be copied"
		}
		fmt.Printf("✔ %d files %s (%s), %d already there, %d left alone (a different file was there), %s of caches left out, %d failed\n",
			res.Copied, verb, format.Size(res.Bytes), res.Present, res.Kept, format.Size(res.Skipped), res.Failed)
		fmt.Println("Programs keep data in the same places on the same system (AppData, Library, .config), so their settings land where they belong.")
		return nil
	}
	return usage
}
