// Command drive-atlas is Drive Atlas: a card index for all your drives.
//
// It remembers what is on every drive you plug in, so you can browse and
// search files – with previews – even after the drive is back on the shelf.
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

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/diskcheck"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/dupes"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/opener"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/plugins"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/scan"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/tui"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/web"
)

// Version is set at build time with -ldflags "-X main.Version=v0.1.0".
var Version = "dev"

const usage = `Drive Atlas – a card index for all your drives

Usage:
  drive-atlas                       open the interactive terminal UI
                                    (started without a terminal, e.g. double-clicked: opens the window app)
  drive-atlas gui [--no-browser] [--addr 127.0.0.1:8080]
                                    open the window app (runs in your web browser, on this computer only)
  drive-atlas drives                list catalogued drives (online/offline) and new ones
  drive-atlas add <path> [flags]    add the drive containing <path> and scan it
  drive-atlas scan [drive] [flags]  rescan a connected drive (all connected if omitted)
  drive-atlas ls <drive>[:folder]   list a folder from the catalog (works offline);
                                    -l: created/modified/taken dates, --json: every stored field
  drive-atlas search <query…>       search all drives, e.g. drive-atlas search ext:cr2 smith
  drive-atlas dupes [flags]         find duplicate files across all drives
  drive-atlas open <drive>:<path>   open a file in its usual app (drive must be connected)
  drive-atlas label <drive> <label>  rename a drive (also updates its .drive-atlas-id marker)
  drive-atlas info <drive> [flags]  show details; set --location, --notes, --role, --auto-sync=false
  drive-atlas fav [add|rm <drive>:<path>]  list or change favorites
  drive-atlas watch [--sync]        print drives as they are connected / disconnected
                                    (--sync: update their catalog automatically)
  drive-atlas forget <drive>        remove a drive from the catalog (drive is untouched)
  drive-atlas qr-label [drive…]     printable labels with a QR code to stick on drives
  drive-atlas plugins               installed plugins (drive-atlas-plugin-<name> programs) and event hooks

Clean up (suggestions first; changes only through plans you apply, with undo):
  drive-atlas versions [--plan N] [--collect]  documents in several versions
  drive-atlas diff <drive>:<path> <drive>:<path>  what changed between two files
  drive-atlas folders [--plan N]    folders that are copies of each other; merge into the best one
  drive-atlas flatten [--plan N|all]  folders nested more than needed ("Shoot/Shoot")
  drive-atlas similar [--threshold 6] photos that look the same (resized, re-exported)
  drive-atlas pairs                 RAW+JPEG pairs and files that lost their partner

Organise (also plans with dry run and undo):
  drive-atlas organize              folders that need sorting (card dumps, "New folder (3)")
  drive-atlas rename-files <drive>:<folder> "{date:YYYYMMDD}_{client}_{seq:4}" --set client=Smith [--plan]
  drive-atlas sort <drive>:<folder> ["{date:YYYY}/{date:YYYY-MM-DD}"] [--plan]
                                    (RAW+JPEG and .xmp files stay together; preview unless --plan)

Publish (copies only; originals are never changed):
  drive-atlas export <drive>:<folder> <new folder> [--preset web|wordpress|instagram|square|email|full]
              [--watermark logo.png] [--keep-gps] [-r]   resized copies, GPS removed
  drive-atlas publish wordpress <folder> --site https://… --user …  one gallery post per folder (drafts)
  drive-atlas publish rclone <folder> <remote>:<path>  S3, Backblaze, Google Drive… via rclone

Protect:
  drive-atlas offload <card> --to <drive>:<folder> --to <other drive>:<folder>
                                    copy a memory card to two drives, checked with SHA-256
  drive-atlas backups               folders of photos that exist on only one drive
  drive-atlas health                full, failing (SMART) or long-unplugged drives
  drive-atlas health check|speed|history <drive>   check a drive now, test its read/write speed, see its history
  drive-atlas reinstall check [--all]  what to save before reinstalling: your files, app data, browser
                                    profiles, dotfiles – and what not to save
  drive-atlas reinstall backup --to <drive>:<folder> [--format folder|tar|tar.gz|tar.zst|tar.bz2|encrypted]
                       --rclone <remote>:<path>   (online, encrypted)
  drive-atlas reinstall restore <backup> [--only Documents,.ssh] [--to <folder>] [--accept-edited]
  drive-atlas backup ls <backup> [folder]  look inside a backup (any format) · drive-atlas backup show <backup>
  drive-atlas image mount|unmount|unpack|homes|import  disk images (.img .dd) and old disks

Understand (on this computer only):
  drive-atlas understand [--ai]     tag photos by colour and light; --ai: describe them with a local
                                    vision model (Ollama) – then search "dog", "sunset", "suns"…
  drive-atlas words                 the photo words in the catalog
  drive-atlas index-desktop         pages for Spotlight / Windows Search / KDE / GNOME search

Work with other apps:
  drive-atlas rate <drive>:<photo> <0-5|x> [--label green]  stars, reject, colour label → XMP sidecar
  drive-atlas cull sync|sessions|undo [session]  write ratings made offline; undo a session
  drive-atlas lightroom             Lightroom catalogs and the folders they manage (plans won't break them)
  drive-atlas folder-store write <drive>:<folder> [-r]  metadata that travels with the folder
  search: rating>=3  stars:5  rejected  -rejected  label:green

  drive-atlas plans · drive-atlas plan <id> · drive-atlas plan rm <id>
  drive-atlas apply <id> [--dry-run]  carry out a plan (steps on unplugged drives wait)
  drive-atlas undo <id>             undo a plan

  drive-atlas version

<drive> is a label, a label prefix or a drive ID. Catalog location: $DRIVE_ATLAS_HOME
or your config folder (see "drive-atlas version").

Search syntax: words, -exclude, ext:jpg,cr2  type:raw|photo|video|doc
  drive:<label>  online  offline  size>10mb  size<1g  date:2024-06
  after:2024-01-01  before:2025  camera:r5  dir  file
  created:2024-06  created-after:  created-before:  modified:2025  modified-after:  modified-before:
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "drive-atlas:", err)
		os.Exit(1)
	}
}

func openStore() (*catalog.Store, error) {
	home, err := catalog.DefaultHome()
	if err != nil {
		return nil, err
	}
	return catalog.Open(home)
}

func run(args []string) error {
	if len(args) == 0 {
		st, err := openStore()
		if err != nil {
			return err
		}
		if !term.IsTerminal() {
			// Double-clicked in a file manager: there is no terminal to draw in.
			if startWindowApp() {
				return nil
			}
			return web.Run(st, web.Options{OpenBrowser: true, AutoQuit: true, Version: Version,
				Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f, a...) }})
		}
		return tui.Run(st)
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	case "version", "--version", "-v":
		home, _ := catalog.DefaultHome()
		fmt.Printf("drive-atlas %s\ncatalog: %s\n", Version, home)
		return nil
	case "gui", "app", "window":
		fs := flag.NewFlagSet("gui", flag.ContinueOnError)
		noBrowser := fs.Bool("no-browser", false, "don't open the browser, just print the address")
		addr := fs.String("addr", "127.0.0.1:0", "address to listen on (keep it on 127.0.0.1)")
		quit := fs.Bool("quit-when-closed", false, "stop about a minute after the last window is closed (used by the menu entry)")
		inBrowser := fs.Bool("browser", false, "show it in the web browser instead of the app window")
		if _, err := parseFlags(fs, rest); err != nil {
			return err
		}
		if !*inBrowser && !*noBrowser && *addr == "127.0.0.1:0" && startWindowApp() {
			fmt.Println("Drive Atlas opened in its own window.")
			return nil
		}
		st, err := openStore()
		if err != nil {
			return err
		}
		return web.Run(st, web.Options{Addr: *addr, OpenBrowser: !*noBrowser, AutoQuit: *quit, Version: Version,
			Logf: func(f string, a ...any) { fmt.Printf(f, a...) }})
	case "ui", "tui":
		st, err := openStore()
		if err != nil {
			return err
		}
		return tui.Run(st)
	}
	st, err := openStore()
	if err != nil {
		return err
	}
	switch cmd {
	case "drives", "list":
		return cmdDrives(st, rest)
	case "add":
		return cmdAdd(st, rest)
	case "scan":
		return cmdScan(st, rest)
	case "ls":
		return cmdLs(st, rest)
	case "search", "find":
		return cmdSearch(st, rest)
	case "dupes", "duplicates":
		return cmdDupes(st, rest)
	case "open":
		return cmdOpen(st, rest)
	case "label", "rename":
		return cmdLabel(st, rest)
	case "info":
		return cmdInfo(st, rest)
	case "watch":
		return cmdWatch(st, rest)
	case "forget":
		return cmdForget(st, rest)
	case "fav", "favorites", "favourites":
		return cmdFav(st, rest)
	case "versions":
		return cmdVersions(st, rest)
	case "diff", "compare":
		return cmdDiff(st, rest)
	case "folders":
		return cmdFolders(st, rest)
	case "flatten":
		return cmdFlatten(st, rest)
	case "similar":
		return cmdSimilar(st, rest)
	case "pairs":
		return cmdPairs(st, rest)
	case "plans":
		return cmdPlans(st, rest)
	case "plan":
		return cmdPlan(st, rest)
	case "apply":
		return cmdApply(st, rest)
	case "undo":
		return cmdUndo(st, rest)
	case "rename-files", "renamefiles":
		return cmdRename(st, rest)
	case "sort":
		return cmdSort(st, rest)
	case "organize", "organise":
		return cmdOrganize(st, rest)
	case "export":
		return cmdExport(st, rest)
	case "publish", "upload":
		return cmdPublish(st, rest)
	case "offload", "import":
		return cmdOffload(st, rest)
	case "backups", "backup-status":
		return cmdBackups(st, rest)
	case "health":
		return cmdHealth(st, rest)
	case "reinstall":
		return cmdReinstall(st, rest)
	case "backup", "backups-ls":
		return cmdBackup(st, rest)
	case "image":
		return cmdImage(st, rest)
	case "understand", "describe":
		return cmdUnderstand(st, rest)
	case "words", "tags":
		return cmdWords(st, rest)
	case "index-desktop":
		return cmdIndexDesktop(st, rest)
	case "rate":
		return cmdRate(st, rest)
	case "cull":
		return cmdCull(st, rest)
	case "lightroom", "lr":
		return cmdLightroom(st, rest)
	case "folder-store":
		return cmdFolderStore(st, rest)
	case "qr-label", "labels":
		return cmdQRLabel(st, rest)
	case "plugins", "hooks":
		return cmdPlugins(st, rest)
	}
	if p, ok := plugins.Find(st.Home, cmd); ok {
		code, err := plugins.Run(p, st.Home, Version, rest)
		if err != nil {
			return err
		}
		if code != 0 {
			os.Exit(code)
		}
		return nil
	}
	return fmt.Errorf("unknown command %q – run `drive-atlas help` (or `drive-atlas plugins` for installed plugins)", cmd)
}

// parseFlags lets flags appear before or after positional arguments.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func color(s, c string) string {
	if !term.IsTerminal() || os.Getenv("NO_COLOR") != "" {
		return s
	}
	return c + s + "\x1b[0m"
}

// ---------- drives ----------

func cmdDrives(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("drives", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	online, matches, err := drives.Connected(st)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not list connected drives:", err)
	}
	drives.TouchConnected(st, matches)
	ds := st.Drives()
	if *asJSON {
		type row struct {
			catalog.Drive
			Online bool   `json:"online"`
			Mount  string `json:"mount,omitempty"`
		}
		var out []row
		for _, d := range ds {
			v, on := online[d.ID]
			out = append(out, row{Drive: d, Online: on, Mount: v.MountPoint})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if len(ds) == 0 {
		fmt.Println("No drives in the catalog yet.")
	} else {
		fmt.Println(color("CATALOGUED DRIVES", "\x1b[1m"))
		sort.SliceStable(ds, func(i, j int) bool {
			_, a := online[ds[i].ID]
			_, b := online[ds[j].ID]
			return a && !b
		})
		for _, d := range ds {
			v, on := online[d.ID]
			status := color("○ offline", "\x1b[90m") + "  seen " + format.Ago(d.LastSeen)
			if on {
				status = color("● online ", "\x1b[32m") + "  at " + v.MountPoint
			}
			loc := ""
			if d.Location != "" {
				loc = "  📍 " + d.Location
			}
			fmt.Printf("  %-28s %s\n", format.Fit(d.Label, 28), status)
			fmt.Printf("  %-28s %s files · %s · scanned %s · id %s%s\n", "",
				format.Int(d.FileCount), format.USize(d.TotalBytes), format.Ago(d.LastScan), shortID(d.ID), loc)
		}
	}
	var fresh []drives.Match
	for _, m := range matches {
		if m.Drive == nil && !drives.OwnDisk(m.Volume) {
			fresh = append(fresh, m)
		}
	}
	if !drives.HomeCatalogued(st) {
		fmt.Println("\nThis computer: catalogue your home folder with  drive-atlas add ~   (or a folder in it:  drive-atlas add ~/Pictures)")
	}
	if len(fresh) > 0 {
		fmt.Println()
		fmt.Println(color("CONNECTED, NOT ADDED YET", "\x1b[1m"))
		for _, m := range fresh {
			v := m.Volume
			extra := ""
			if m.Marker != nil {
				extra = fmt.Sprintf("  (has %s from another catalog: %q)", drives.MarkerName, m.Marker.Label)
			}
			if m.Clone {
				extra = "  ⚠ looks like a clone of another connected drive"
			}
			kind := ""
			if v.System {
				kind = " [system]"
			} else if v.Removable {
				kind = " [removable]"
			}
			fmt.Printf("  + %-26s %s  %s %s%s%s\n", format.Fit(v.Display(), 26), v.MountPoint,
				format.USize(v.Capacity), v.FSType, kind, extra)
		}
		fmt.Println("\n  Add one with:  drive-atlas add <mount point> --label \"My label\"")
	}
	return nil
}

// ---------- add / scan ----------

func scanFlags(fs *flag.FlagSet) (*string, *string, *bool, *bool) {
	thumbs := fs.String("thumbs", "", "previews to keep: none, cover (one per folder), all (small, every photo) or large (1024 px, every photo); default: as before, or cover")
	hash := fs.String("hash", "none", "precompute hashes for offline duplicate search: none, quick or full")
	noExif := fs.Bool("no-exif", false, "don't read photo metadata")
	skipHidden := fs.Bool("skip-hidden", false, "skip hidden files and folders")
	return thumbs, hash, noExif, skipHidden
}

func cmdAdd(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	label := fs.String("label", "", "label for the drive, e.g. \"Weddings 2024 – SSD #3\"")
	location := fs.String("location", "", "where the drive is kept, e.g. \"shelf B\"")
	role := fs.String("role", "", "working, archive, backup or system")
	noMarker := fs.Bool("no-marker", false, "don't write the hidden .drive-atlas-id file (use for camera cards / client drives)")
	noScan := fs.Bool("no-scan", false, "only register, don't scan")
	whole := fs.Bool("whole", false, "scan the whole drive even if <path> is a sub-folder")
	thumbs, hash, noExif, skipHidden := scanFlags(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: drive-atlas add <path> [--label L] [--location L] [--no-marker] [--thumbs cover|all|none]")
	}
	target, err := drives.ExpandPath(pos[0])
	if err != nil {
		return err
	}
	scanOpt := scan.Options{Thumbs: scan.ThumbMode(*thumbs), Hash: *hash, NoExif: *noExif, SkipHidden: *skipHidden}
	vol, err := drives.ResolveMount(target)
	if err != nil || drives.OwnDisk(vol) {
		// This computer's own disk: catalogue the folder on its own.
		if *whole {
			return errors.New("--whole can't be used on this computer's own disk; add your home folder (drive-atlas add ~) or a folder inside it")
		}
		return addFolder(st, target, *label, *location, *role, *noScan, scanOpt)
	}
	d, warn, err := drives.Register(st, vol, *label, *noMarker)
	if err != nil {
		return err
	}
	if *location != "" || *role != "" {
		_ = st.UpdateDrive(d.ID, func(dd *catalog.Drive) {
			if *location != "" {
				dd.Location = *location
			}
			if *role != "" {
				dd.Role = *role
			}
		})
	}
	if warn != "" {
		fmt.Fprintln(os.Stderr, "warning:", warn)
	}
	fmt.Printf("Added %s (%s at %s, id %s)\n", color(d.Label, "\x1b[1m"), format.USize(vol.Capacity), vol.MountPoint, d.ID)
	if *noScan {
		return nil
	}
	sub := ""
	if !*whole {
		if rel, err := filepath.Rel(vol.MountPoint, target); err == nil && rel != "." {
			sub = filepath.ToSlash(rel)
			fmt.Printf("Scanning only the folder %s (use --whole for the entire drive)\n", sub)
		}
	}
	d, _ = st.Drive(d.ID)
	return doScan(st, d, vol, sub, scanOpt)
}

// addFolder catalogues the home folder or a folder inside it as its own
// entry. Nothing is written to this computer's disk.
func addFolder(st *catalog.Store, target, label, location, role string, noScan bool, opt scan.Options) error {
	d, err := drives.AddFolder(st, target, label)
	if err != nil {
		return err
	}
	if location != "" || role != "" {
		_ = st.UpdateDrive(d.ID, func(dd *catalog.Drive) {
			if location != "" {
				dd.Location = location
			}
			if role != "" {
				dd.Role = role
			}
		})
	}
	fmt.Printf("Added %s (folder %s on this computer, id %s)\n", color(d.Label, "\x1b[1m"), d.Folder, d.ID)
	if noScan {
		return nil
	}
	d, _ = st.Drive(d.ID)
	return doScan(st, d, drives.FolderVolume(d.Folder), "", opt)
}

func cmdScan(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	thumbs, hash, noExif, skipHidden := scanFlags(fs)
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	opt := scan.Options{Thumbs: scan.ThumbMode(*thumbs), Hash: *hash, NoExif: *noExif, SkipHidden: *skipHidden}
	online, matches, err := drives.Connected(st)
	if err != nil {
		return err
	}
	drives.TouchConnected(st, matches)
	var targets []catalog.Drive
	if len(pos) == 0 {
		for _, d := range st.Drives() {
			if _, ok := online[d.ID]; ok && !(d.Role == "system" && d.ScanRoot == "") {
				targets = append(targets, d)
			}
		}
		if len(targets) == 0 {
			return errors.New("no catalogued drive is connected (add one with `drive-atlas add <path>`)")
		}
	} else {
		for _, ref := range pos {
			d, err := st.FindDrive(ref)
			if err != nil {
				return err
			}
			targets = append(targets, d)
		}
	}
	for _, d := range targets {
		vol, ok := online[d.ID]
		if !ok {
			msg := d.Label + " is not connected"
			if d.Location != "" {
				msg += " (location: " + d.Location + ")"
			}
			return errors.New(msg)
		}
		if err := doScan(st, d, vol, d.ScanRoot, opt); err != nil {
			return err
		}
	}
	return nil
}

func doScan(st *catalog.Store, d catalog.Drive, vol drives.Volume, sub string, opt scan.Options) error {
	tty := term.IsTerminal()
	opt.Progress = func(p scan.Progress) {
		if !tty {
			return
		}
		var s string
		if p.Phase == "thumbs" {
			s = fmt.Sprintf("  previews %d/%d  %s", p.Thumbs, p.Total, p.Path)
		} else {
			s = fmt.Sprintf("  %s files  %s  %s", format.Int(int(p.Files)), format.Size(p.Bytes), p.Path)
		}
		w, _ := term.Size()
		fmt.Fprintf(os.Stderr, "\r%s\x1b[K", format.Fit(s, w-1))
	}
	fmt.Printf("Scanning %s at %s …\n", d.Label, filepath.Join(vol.MountPoint, filepath.FromSlash(sub)))
	res, err := scan.Drive(st, d, vol.MountPoint, sub, opt)
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	fmt.Printf("✔ %s: %s files, %s folders, %s, %d previews in %s\n", d.Label, format.Int(res.Files),
		format.Int(res.Dirs), format.Size(res.Bytes), res.Thumbs, res.Duration.Round(10*time.Millisecond))
	fireHooks(st, "scan-done", map[string]any{"drive": d.ID, "label": d.Label, "files": res.Files, "folders": res.Dirs, "bytes": res.Bytes})
	if len(res.Changed) > 0 {
		fmt.Printf("  %d files changed since their folder store was written (another program?), e.g.:\n", len(res.Changed))
		for i, c := range res.Changed {
			if i >= 5 {
				break
			}
			fmt.Printf("    %s: %s\n", c.Path, c.Reason)
		}
	}
	if res.Errors > 0 {
		fmt.Printf("  %d items could not be read, e.g.:\n", res.Errors)
		for _, e := range res.FirstErrors {
			fmt.Println("   ", e)
		}
	}
	return nil
}

// ---------- ls / search / open ----------

func splitRef(s string) (string, string) {
	// "Label:folder/sub" – but keep Windows drive letters ("E:\...") intact.
	if i := strings.Index(s, ":"); i > 0 && !(i == 1 && len(s) > 2 && (s[2] == '\\' || s[2] == '/')) {
		return s[:i], strings.Trim(s[i+1:], "/")
	}
	return s, ""
}

func cmdLs(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	recursive := fs.Bool("r", false, "list recursively")
	long := fs.Bool("l", false, "long list: created, modified and photo-taken dates too")
	asJSON := fs.Bool("json", false, "output JSON with every stored field")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: drive-atlas ls <drive>[:folder] [-r] [-l] [--json]")
	}
	ref, dir := splitRef(pos[0])
	d, err := st.FindDrive(ref)
	if err != nil {
		return err
	}
	es, err := st.Entries(d.ID)
	if err != nil {
		return err
	}
	var rows []catalog.Entry
	for _, e := range es {
		if *recursive {
			if dir == "" || e.Path == dir || strings.HasPrefix(e.Path, dir+"/") {
				rows = append(rows, e)
			}
		} else if e.Dir() == dir {
			rows = append(rows, e)
		}
	}
	if len(rows) == 0 {
		return fmt.Errorf("nothing catalogued in %s:/%s", d.Label, dir)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if !*recursive && rows[i].IsDir != rows[j].IsDir {
			return rows[i].IsDir
		}
		return strings.ToLower(rows[i].Path) < strings.ToLower(rows[j].Path)
	})
	if *asJSON {
		type row struct {
			Name     string `json:"name"`
			Path     string `json:"path"`
			Dir      bool   `json:"dir,omitempty"`
			Ext      string `json:"ext,omitempty"`
			Size     int64  `json:"size"`
			Created  string `json:"created,omitempty"`
			Modified string `json:"modified"`
			Taken    string `json:"taken,omitempty"`
			Camera   string `json:"camera,omitempty"`
		}
		iso := func(u int64) string {
			if u == 0 {
				return ""
			}
			return time.Unix(u, 0).Format(time.RFC3339)
		}
		out := []row{}
		for _, e := range rows {
			ext := e.Ext()
			if e.IsDir {
				ext = ""
			}
			out = append(out, row{e.Name(), e.Path, e.IsDir, ext, e.Size, iso(e.Created), iso(e.ModTime), iso(e.Taken), e.Camera})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	if *long {
		fmt.Println(color(fmt.Sprintf("%9s  %-16s  %-16s  %-16s  %s", "Size", "Created", "Modified", "Taken", "Name"), "\x1b[1m"))
	}
	for _, e := range rows {
		name := e.Name()
		if *recursive {
			name = e.Path
		}
		size := ""
		if !e.IsDir {
			size = format.Size(e.Size)
		} else {
			name = color(name+"/", "\x1b[36m")
		}
		if *long {
			fmt.Printf("%9s  %-16s  %-16s  %-16s  %s\n", size, format.Date(e.Created), format.Date(e.ModTime), format.Date(e.Taken), name)
		} else {
			fmt.Printf("%9s  %16s  %s\n", size, format.Date(e.ModTime), name)
		}
	}
	return nil
}

func onlineSet(st *catalog.Store) map[string]bool {
	online, _, _ := drives.Connected(st)
	set := map[string]bool{}
	for id := range online {
		set[id] = true
	}
	return set
}

func cmdSearch(st *catalog.Store, args []string) error {
	// Flags are picked out by hand: "-word" in a query means "exclude word".
	limitV, asJSONV := 200, false
	limit, asJSON := &limitV, &asJSONV
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json" || a == "-json":
			*asJSON = true
		case (a == "--limit" || a == "-limit") && i+1 < len(args):
			n, err := fmt.Sscan(args[i+1], limit)
			if n != 1 || err != nil {
				return fmt.Errorf("bad --limit %q", args[i+1])
			}
			i++
		case strings.HasPrefix(a, "--limit="):
			if _, err := fmt.Sscan(strings.TrimPrefix(a, "--limit="), limit); err != nil {
				return fmt.Errorf("bad %s", a)
			}
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 {
		return errors.New("usage: drive-atlas search <query…>   (see `drive-atlas help` for the syntax)")
	}
	q, err := query.Parse(strings.Join(pos, " "))
	if err != nil {
		return err
	}
	hits, total, err := query.Run(st, q, onlineSet(st), *limit)
	if err != nil {
		return err
	}
	if *asJSON {
		type row struct {
			Drive   string `json:"drive"`
			DriveID string `json:"driveId"`
			Online  bool   `json:"online"`
			Path    string `json:"path"`
			Size    int64  `json:"size"`
			Dir     bool   `json:"dir,omitempty"`
			Ext     string `json:"ext,omitempty"`
			Created int64  `json:"created,omitempty"`
			ModTime int64  `json:"modTime"`
			Taken   int64  `json:"taken,omitempty"`
			Camera  string `json:"camera,omitempty"`
		}
		out := []row{}
		for _, h := range hits {
			out = append(out, row{h.Drive.Label, h.Drive.ID, h.Online, h.Entry.Path, h.Entry.Size, h.Entry.IsDir,
				h.Entry.Ext(), h.Entry.Created, h.Entry.ModTime, h.Entry.Taken, h.Entry.Camera})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	for _, h := range hits {
		icon := color("○", "\x1b[90m")
		if h.Online {
			icon = color("●", "\x1b[32m")
		}
		p := h.Entry.Path
		size := ""
		if h.Entry.IsDir {
			p += "/"
		} else {
			size = format.Size(h.Entry.Size)
		}
		fmt.Printf("%s %s:%s  %s\n", icon, color(h.Drive.Label, "\x1b[1m"), p, color(size, "\x1b[90m"))
	}
	if total > len(hits) {
		fmt.Printf("… %s more (use --limit 0 to show all)\n", format.Int(total-len(hits)))
	}
	fmt.Printf("%s results\n", format.Int(total))
	return nil
}

func cmdOpen(st *catalog.Store, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: drive-atlas open <drive>:<path>")
	}
	ref, rel := splitRef(args[0])
	d, err := st.FindDrive(ref)
	if err != nil {
		return err
	}
	online, _, err := drives.Connected(st)
	if err != nil {
		return err
	}
	vol, ok := online[d.ID]
	if !ok {
		msg := d.Label + " is offline – connect it first"
		if d.Location != "" {
			msg += " (location: " + d.Location + ")"
		}
		return errors.New(msg)
	}
	p := filepath.Join(vol.MountPoint, filepath.FromSlash(d.ScanRoot), filepath.FromSlash(rel))
	if _, err := os.Stat(p); err != nil {
		return err
	}
	return opener.Open(p)
}

// ---------- dupes ----------

func cmdDupes(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("dupes", flag.ContinueOnError)
	minSize := fs.String("min-size", "1kb", "ignore files smaller than this")
	quick := fs.Bool("quick", false, "compare by quick hash only (faster)")
	limit := fs.Int("limit", 50, "maximum groups to print (0 = all)")
	driveFilter := fs.String("drive", "", "only show groups that involve this drive")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	min, err := query.ParseSize(*minSize)
	if err != nil {
		return err
	}
	online, matches, err := drives.Connected(st)
	if err != nil {
		return err
	}
	drives.TouchConnected(st, matches)
	mounts := map[string]string{}
	for id, v := range online {
		mounts[id] = v.MountPoint
	}
	tty := term.IsTerminal()
	groups, err := dupes.Find(st, dupes.Options{MinSize: min, Online: mounts, QuickOnly: *quick,
		Progress: func(done, total int) {
			if tty {
				fmt.Fprintf(os.Stderr, "\r  comparing %d/%d candidates\x1b[K", done, total)
			}
		}})
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	labels := map[string]string{}
	for _, d := range st.Drives() {
		labels[d.ID] = d.Label
	}
	if *driveFilter != "" {
		d, err := st.FindDrive(*driveFilter)
		if err != nil {
			return err
		}
		var kept []dupes.Group
		for _, g := range groups {
			for _, m := range g.Members {
				if m.DriveID == d.ID {
					kept = append(kept, g)
					break
				}
			}
		}
		groups = kept
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(groups)
	}
	var wasted int64
	for _, g := range groups {
		wasted += g.Wasted()
	}
	for i, g := range groups {
		if *limit > 0 && i >= *limit {
			fmt.Printf("… %d more groups (use --limit 0)\n", len(groups)-i)
			break
		}
		kind := "identical"
		if !g.Exact {
			kind = "very likely identical (some copies offline, compared by quick hash)"
		}
		fmt.Printf("%s  %d copies · %s each · %s\n", color(path.Base(g.Members[0].Path), "\x1b[1m"),
			len(g.Members), format.Size(g.Size), kind)
		for _, m := range g.Members {
			icon := color("○", "\x1b[90m")
			if m.Online {
				icon = color("●", "\x1b[32m")
			}
			fmt.Printf("   %s %s:%s\n", icon, labels[m.DriveID], m.Path)
		}
	}
	fmt.Printf("\n%d duplicate groups · %s could be freed\n", len(groups), format.Size(wasted))
	fmt.Println("Nothing was changed. Copies on backup drives are usually there on purpose.")
	return nil
}

// ---------- label / info / forget / watch ----------

func cmdLabel(st *catalog.Store, args []string) error {
	if len(args) < 2 {
		return errors.New("usage: drive-atlas label <drive> <new label>")
	}
	d, err := st.FindDrive(args[0])
	if err != nil {
		return err
	}
	label := strings.Join(args[1:], " ")
	if err := st.UpdateDrive(d.ID, func(dd *catalog.Drive) { dd.Label = label }); err != nil {
		return err
	}
	online, _, _ := drives.Connected(st)
	if vol, ok := online[d.ID]; ok {
		if m, err := drives.ReadMarker(vol.MountPoint); err == nil && m.ID == d.ID {
			m.Label = label
			if err := drives.WriteMarker(vol.MountPoint, m); err != nil {
				fmt.Fprintln(os.Stderr, "warning: could not update marker:", err)
			}
		}
	}
	fmt.Printf("%s → %s\n", d.Label, label)
	return nil
}

func cmdInfo(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	location := fs.String("location", "\x00", "set where the drive is kept")
	notes := fs.String("notes", "\x00", "set free-text notes")
	role := fs.String("role", "\x00", "set role: working, archive, backup, system")
	autoSync := fs.String("auto-sync", "", "true/false: rescan automatically when plugged in")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: drive-atlas info <drive> [--location L] [--notes N] [--role R]")
	}
	d, err := st.FindDrive(pos[0])
	if err != nil {
		return err
	}
	if *location != "\x00" || *notes != "\x00" || *role != "\x00" || *autoSync != "" {
		if err := st.UpdateDrive(d.ID, func(dd *catalog.Drive) {
			if *location != "\x00" {
				dd.Location = *location
			}
			if *notes != "\x00" {
				dd.Notes = *notes
			}
			if *role != "\x00" {
				dd.Role = *role
			}
			if *autoSync != "" {
				dd.NoAutoSync = *autoSync == "false" || *autoSync == "no" || *autoSync == "0"
			}
		}); err != nil {
			return err
		}
		d, _ = st.Drive(d.ID)
	}
	online, _, _ := drives.Connected(st)
	vol, on := online[d.ID]
	kv := func(k, v string) {
		if v != "" {
			fmt.Printf("  %-10s %s\n", k, v)
		}
	}
	fmt.Println(color(d.Label, "\x1b[1m"))
	if on {
		kv("Status", "● connected at "+vol.MountPoint)
	} else {
		kv("Status", "○ offline, last seen "+format.Ago(d.LastSeen)+" at "+d.LastMount)
	}
	kv("Location", d.Location)
	kv("Role", d.Role)
	kv("Notes", d.Notes)
	kv("Files", format.Int(d.FileCount)+" ("+format.USize(d.TotalBytes)+")")
	kv("Capacity", format.USize(d.Capacity))
	kv("FS", d.FSType)
	kv("Scanned", format.Ago(d.LastScan))
	if d.Folder != "" {
		kv("Folder", d.Folder+" (on "+d.Host+")")
	} else {
		kv("Folder", d.ScanRoot)
	}
	kv("UUID", d.UUID)
	kv("Hardware", d.HardwareID)
	ident := "fingerprint"
	if d.HasMarker {
		ident = drives.MarkerName + " marker"
	}
	if d.Folder != "" {
		ident = "folder path on this computer (nothing written there)"
	}
	kv("Identity", ident)
	kv("Previews", d.ThumbMode)
	if d.Folder != "" {
		kv("Auto-sync", "off for folders on this computer – rescan with `drive-atlas scan`")
	} else if d.NoAutoSync {
		kv("Auto-sync", "off")
	} else {
		kv("Auto-sync", "on (when plugged in, in the app or `drive-atlas watch --sync`)")
	}
	kv("ID", d.ID)
	return nil
}

func cmdForget(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("forget", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "don't ask for confirmation")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: drive-atlas forget <drive> [--yes]")
	}
	d, err := st.FindDrive(pos[0])
	if err != nil {
		return err
	}
	if !*yes {
		fmt.Printf("Remove %s (%s files) from the catalog? Files on the drive are not touched. [y/N] ",
			d.Label, format.Int(d.FileCount))
		var ans string
		fmt.Scanln(&ans)
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" && a != "j" && a != "jā" {
			fmt.Println("Cancelled.")
			return nil
		}
	}
	if err := st.RemoveDrive(d.ID); err != nil {
		return err
	}
	fmt.Println("Forgot", d.Label)
	return nil
}

func cmdWatch(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	sync := fs.Bool("sync", false, "rescan catalogued drives automatically when they are plugged in")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	var w drives.Watcher
	if _, _, err := w.Poll(); err != nil {
		return err
	}
	fmt.Println("Watching for drives… (Ctrl+C to stop)")
	connectedAt := map[string]time.Time{}
	for {
		time.Sleep(2 * time.Second)
		evs, _, err := w.Poll()
		if err != nil {
			return err
		}
		if len(evs) == 0 {
			continue
		}
		_ = st.Reload()
		online, matches, _ := drives.Connected(st)
		drives.TouchConnected(st, matches)
		for _, e := range evs {
			name := e.Volume.Display()
			known := false
			for id, v := range online {
				if v.MountPoint == e.Volume.MountPoint {
					if d, ok := st.Drive(id); ok {
						name, known = d.Label, true
					}
				}
			}
			ts := time.Now().Format("15:04:05")
			if e.Connected {
				extra := ""
				if !known {
					extra = "  (new – add with: drive-atlas add " + e.Volume.MountPoint + ")"
				}
				fmt.Printf("%s  🔌 connected     %s at %s%s\n", ts, name, e.Volume.MountPoint, extra)
				for id, v := range online {
					if d, ok := st.Drive(id); ok && v.MountPoint == e.Volume.MountPoint {
						connectedAt[d.ID] = time.Now()
						if r, checked := diskcheck.OnConnect(st, d, v); checked {
							fmt.Printf("           %s health: %s\n", levelIcon(r.Level), r.Summary)
						}
					}
				}
				if known && *sync {
					for id, v := range online {
						d, ok := st.Drive(id)
						if v.MountPoint == e.Volume.MountPoint && ok && !d.NoAutoSync && d.Role != "system" && d.Folder == "" {
							_ = doScan(st, d, v, d.ScanRoot, scan.Options{})
						}
					}
				}
			} else {
				for _, d := range st.Drives() {
					if d.LastMount == e.Volume.MountPoint {
						name = d.Label
						diskcheck.OnDisconnect(st, d.ID, connectedAt[d.ID])
						delete(connectedAt, d.ID)
					}
				}
				fmt.Printf("%s  ⏏  disconnected  %s (still searchable offline)\n", ts, name)
			}
		}
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func cmdFav(st *catalog.Store, args []string) error {
	if len(args) >= 2 && (args[0] == "add" || args[0] == "rm" || args[0] == "remove") {
		ref, rel := splitRef(args[1])
		d, err := st.FindDrive(ref)
		if err != nil {
			return err
		}
		note := strings.Join(args[2:], " ")
		if err := st.SetFavorite(d.ID, strings.Trim(rel, "/"), note, args[0] == "add"); err != nil {
			return err
		}
		if args[0] == "add" {
			fmt.Printf("★ %s:%s\n", d.Label, rel)
		} else {
			fmt.Printf("Removed %s:%s\n", d.Label, rel)
		}
		return nil
	}
	if len(args) > 0 {
		return errors.New("usage: drive-atlas fav            list favorites\n       drive-atlas fav add <drive>:<path> [note]\n       drive-atlas fav rm <drive>:<path>")
	}
	favs := st.Favorites()
	if len(favs) == 0 {
		fmt.Println("No favorites yet. Add one with: drive-atlas fav add <drive>:<path>")
		return nil
	}
	online := onlineSet(st)
	for _, f := range favs {
		d, ok := st.Drive(f.DriveID)
		if !ok {
			continue
		}
		icon := color("○", "\x1b[90m")
		if online[d.ID] {
			icon = color("●", "\x1b[32m")
		}
		note := ""
		if f.Note != "" {
			note = "  – " + f.Note
		}
		fmt.Printf("★ %s %s:%s%s\n", icon, d.Label, f.Path, note)
	}
	return nil
}
