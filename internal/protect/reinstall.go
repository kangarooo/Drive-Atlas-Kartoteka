package protect

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Folders whose content can be downloaded or rebuilt again; they are left
// out of a reinstall backup.
var rebuildable = []string{
	".cache", "cache", "caches", "Cache", "Caches", "Code Cache", "GPUCache", "node_modules", ".npm", ".yarn", ".pnpm-store",
	".cargo/registry", ".rustup", ".gradle", ".m2", "go/pkg", ".local/share/Trash", ".Trash", "Trash",
	"Library/Caches", "AppData/Local/Temp", "AppData/Local/Packages", ".steam", "Steam",
	".local/share/Steam", ".wine", "VirtualBox VMs", ".vagrant.d", ".android",
	// Snap (~/snap/<name>/…) and Flatpak (~/.var/app/<id>/config, data) keep real settings: only
	// their caches go. Programs, runtimes and container images download again.
	".local/share/flatpak/repo", ".local/share/flatpak/app", ".local/share/flatpak/runtime", ".local/share/flatpak/appstream",
	".docker/buildx", ".minikube/cache", ".minikube/machines", ".kube/cache",
	".local/share/containers/storage/overlay", ".local/share/containers/storage/overlay-images",
	".local/share/containers/storage/overlay-layers", ".local/share/containers/storage/vfs", ".local/share/containers/cache",
	".local/share/gnome-boxes/sources",
	"__pycache__", ".venv", "venv", ".tox", ".mypy_cache", ".pytest_cache", "target/debug", "target/release",
}

func rebuild(rel string) bool {
	p := "/" + rel + "/"
	for _, r := range rebuildable {
		if strings.Contains(p, "/"+r+"/") {
			return true
		}
	}
	return false
}

// Unique is what a reinstall backup takes from this computer.
type Unique struct {
	DriveID   string          `json:"drive"`
	Folder    string          `json:"folder"` // the home folder
	All       bool            `json:"all"`    // all user files, not only those no other drive has
	Files     int             `json:"files"`
	Bytes     int64           `json:"bytes"`
	Skipped   int64           `json:"skipped"`   // bytes in caches and other rebuildable folders
	Elsewhere int64           `json:"elsewhere"` // bytes left out because another drive has them
	Groups    []UniqueGroup   `json:"groups"`    // by top-level folder
	Locations []FoundLocation `json:"locations"`
	AppData   []AppDataArea   `json:"appData"`
	DotFiles  []AppData       `json:"dotFiles,omitempty"`
	Education []string        `json:"education"`
	KeyFiles  []string        `json:"keyFiles,omitempty"` // password databases, wallets, licences
	Paths     []string        `json:"-"`
	Covered   []string        `json:"-"` // left out because another drive has them (still safe)
	Scanned   time.Time       `json:"scanned"`
	// Choices compares how much each kind of backup would take.
	Choices []Choice `json:"choices"`
	// System lists settings outside the home folder (Linux /etc), copied too.
	System []SysFile `json:"systemConfig,omitempty"`
	// Apps lists installed programs with their data and whether it is saved
	// (filled in by WithApps).
	Apps  []apps.App `json:"apps,omitempty"`
	all   int64      // bytes of every user file without caches (the "main folders" choice)
	allN  int
	home  int64 // bytes of the whole catalogued home folder
	homeN int
}

// UniqueGroup sums unique files under one top-level folder.
type UniqueGroup struct {
	Folder string `json:"folder"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
}

var keyExt = map[string]bool{"kdbx": true, "kdb": true, "1pif": true, "opvault": true, "wallet": true, "keychain": true,
	"keychain-db": true, "pem": true, "p12": true, "pfx": true, "key": true, "ovpn": true, "lic": true, "license": true}

// HomeEntry returns the catalogued home folder of this computer.
func HomeEntry(store *catalog.Store, home string) (catalog.Drive, bool) {
	host, _ := os.Hostname()
	for _, d := range store.Drives() {
		if d.Folder != "" && filepath.Clean(d.Folder) == filepath.Clean(home) && (d.Host == "" || strings.EqualFold(d.Host, host)) {
			return d, true
		}
	}
	return catalog.Drive{}, false
}

// SelectOptions choose what a reinstall backup takes.
type SelectOptions struct {
	All  bool   // every user file (caches excepted), not only what no other drive has
	GOOS string // for tests; default: this computer's
}

// OnlyHere finds the files of this computer's home folder (as catalogued)
// that no other drive in the catalog holds – what a reinstall would lose.
func OnlyHere(store *catalog.Store, homeDrive catalog.Drive) (Unique, error) {
	return Select(store, homeDrive, SelectOptions{})
}

// Select picks the files of the catalogued home folder for a reinstall
// backup: those no other drive holds (or all of them), without caches –
// except known places where programs keep real data, which are always kept.
// It also gathers what to tell people: known app-data places, the app-data
// folders, dotfiles and advice.
func Select(store *catalog.Store, homeDrive catalog.Drive, opt SelectOptions) (Unique, error) {
	goos := opt.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	es, err := store.Entries(homeDrive.ID)
	if err != nil {
		return Unique{}, err
	}
	elsewhere := map[string]bool{}
	if !opt.All {
		for _, d := range store.Drives() {
			if d.ID == homeDrive.ID {
				continue
			}
			others, _ := store.Entries(d.ID)
			for _, e := range others {
				if !e.IsDir {
					elsewhere[fmt.Sprintf("%s:%d", strings.ToLower(e.Name()), e.Size)] = true
					if e.Hash != "" {
						elsewhere["h:"+e.Hash] = true
					}
				}
			}
		}
	}
	u := Unique{DriveID: homeDrive.ID, Folder: homeDrive.Folder, Scanned: homeDrive.LastScan, All: opt.All, Education: Education(goos)}
	groups := map[string]*UniqueGroup{}
	var files []string
	var sizes []int64
	newest := newestSnapRevisions(es)
	for _, e := range es {
		if e.IsDir {
			continue
		}
		files = append(files, e.Path)
		sizes = append(sizes, e.Size)
		if e.Size == 0 {
			continue
		}
		u.home += e.Size
		u.homeN++
		if cacheName(e.Path) || rebuild(e.Path) && !InLocation(e.Path, goos) || oldSnapRevision(e.Path, newest) {
			u.Skipped += e.Size
			continue
		}
		u.all += e.Size
		u.allN++
		if !opt.All && (elsewhere[fmt.Sprintf("%s:%d", strings.ToLower(e.Name()), e.Size)] || (e.Hash != "" && elsewhere["h:"+e.Hash])) {
			u.Elsewhere += e.Size
			u.Covered = append(u.Covered, e.Path)
			continue
		}
		u.Files++
		u.Bytes += e.Size
		u.Paths = append(u.Paths, e.Path)
		top := e.Path
		if i := strings.Index(top, "/"); i >= 0 {
			top = top[:i]
		} else {
			top = "(files in the home folder itself)"
		}
		g := groups[top]
		if g == nil {
			g = &UniqueGroup{Folder: top}
			groups[top] = g
		}
		g.Files++
		g.Bytes += e.Size
		if keyExt[e.Ext()] {
			u.KeyFiles = append(u.KeyFiles, e.Path)
		}
	}
	for _, g := range groups {
		u.Groups = append(u.Groups, *g)
	}
	sort.Slice(u.Groups, func(i, j int) bool { return u.Groups[i].Bytes > u.Groups[j].Bytes })
	u.Choices = choices(u, homeDrive)
	if goos == runtime.GOOS {
		u.System = SystemConfig(goos)
	}
	u.Locations = FindLocations(files, sizes, goos)
	u.AppData = AppDataOverview(files, sizes, goos)
	if goos != "windows" {
		u.DotFiles = DotFiles(files, sizes)
	}
	return u, nil
}

// cacheName: a path through a folder that is a cache even inside a program's
// data (browser caches are big and rebuilt by themselves).
func cacheName(rel string) bool {
	for _, c := range []string{"/Cache/", "/cache/", "/Code Cache/", "/GPUCache/", "/Service Worker/CacheStorage/", "/cache2/", "/ShaderCache/", "/GrShaderCache/"} {
		if strings.Contains("/"+rel, c) {
			return true
		}
	}
	return false
}

// BackupResult reports a reinstall backup.
type BackupResult struct {
	Folder  string   `json:"folder"` // where it went (absolute)
	Copied  int      `json:"copied"`
	Present int      `json:"present"`
	Failed  int      `json:"failed"`
	Bytes   int64    `json:"bytes"`
	Errors  []string `json:"errors,omitempty"`
}

// Manifest is written next to a reinstall backup.
type Manifest struct {
	Made    time.Time         `json:"made"`
	Host    string            `json:"host"`
	Home    string            `json:"home"`
	Files   map[string]string `json:"files"` // relative path -> sha256
	Version int               `json:"version"`
}

// BackupUnique copies the files only this computer has (see OnlyHere) into
// <target>/<computer>-<date>/home/…, checked with SHA-256, together with a
// list of installed programs, a checklist and a manifest for restoring.
func BackupUnique(store *catalog.Store, u Unique, t Target, progress func(done, total int, name string)) (BackupResult, error) {
	host, _ := os.Hostname()
	if host == "" {
		host = "computer"
	}
	base := filepath.Join(t.Root, filepath.FromSlash(t.Folder), safe(host)+"-"+time.Now().Format("2006-01-02"))
	if inside(base, u.Folder) {
		return BackupResult{}, errors.New("the backup can't go inside the home folder it backs up; choose another drive")
	}
	if len(u.Paths) == 0 {
		return BackupResult{}, ErrNothingToSave
	}
	res := BackupResult{Folder: base}
	man := Manifest{Made: time.Now(), Host: host, Home: u.Folder, Files: map[string]string{}, Version: 1}
	var added []catalog.Entry
	for i, rel := range u.Paths {
		src := filepath.Join(u.Folder, filepath.FromSlash(rel))
		sum, err := hashFile(src)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
			continue
		}
		st, err := copyVerified(src, filepath.Join(base, "home", filepath.FromSlash(rel)), sum)
		switch {
		case err != nil:
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
		case st == "already there":
			res.Present++
			man.Files[rel] = sum
		default:
			res.Copied++
			man.Files[rel] = sum
			if info, err := os.Stat(src); err == nil {
				res.Bytes += info.Size()
				catRel, _ := filepath.Rel(t.Root, filepath.Join(base, "home", filepath.FromSlash(rel)))
				added = append(added, catalog.Entry{Path: filepath.ToSlash(catRel), Size: info.Size(), ModTime: info.ModTime().Unix(), Hash: sum})
			}
		}
		if progress != nil {
			progress(i+1, len(u.Paths), rel)
		}
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return res, err
	}
	_ = os.WriteFile(filepath.Join(base, "INSTALLED-PROGRAMS.txt"), []byte(InstalledApps()), 0o644)
	writeAppFiles(base, u)
	res.Errors = append(res.Errors, writeSystemFiles(base, u)...)
	_ = os.WriteFile(filepath.Join(base, "CHECKLIST.txt"), []byte(checklist(u)), 0o644)
	b, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(base, "manifest.json"), b, 0o644); err != nil {
		return res, err
	}
	if len(added) > 0 {
		_ = addToCatalog(store, t.DriveID, added)
	}
	return res, nil
}

func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>| `, r) {
			return '-'
		}
		return r
	}, s)
}

func checklist(u Unique) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Before reinstalling – made by Drive Atlas on %s\nHome folder: %s\n\n", time.Now().Format("2006-01-02 15:04"), u.Folder)
	fmt.Fprintf(&b, "Copied here: %d files that no other catalogued drive had.\n\n", u.Files)
	b.WriteString("Good to know:\n")
	for _, e := range u.Education {
		b.WriteString("  • " + e + "\n")
	}
	b.WriteString("\nPlaces where programs keep data on this computer:\n")
	for _, l := range u.Locations {
		mark := "[x]"
		if l.Outside {
			mark = "[ ] copy by hand:"
		}
		fmt.Fprintf(&b, "%s %s – %s", mark, l.Name, strings.Join(l.Paths, ", "))
		if l.Advice != "" {
			fmt.Fprintf(&b, " (%s)", l.Advice)
		}
		b.WriteString("\n")
	}
	if len(u.KeyFiles) > 0 {
		b.WriteString("\nKey files found (password databases, certificates, licences):\n")
		for _, k := range u.KeyFiles {
			b.WriteString("  ~/" + k + "\n")
		}
	}
	b.WriteString(`
Also:
[ ] Licence keys of paid programs (Adobe, Office, Capture One, DxO…) – deactivate them first
[ ] Browser passwords: export them, or check that sync is on
[ ] Two-factor authentication: recovery codes, authenticator app on your phone
[ ] Wi-Fi passwords, VPN settings, printer drivers
[ ] Files on the desktop and in Downloads that you still need
[ ] Program list: INSTALLED-APPS.txt (✓ = its settings are saved); reinstall-apps.sh installs them again
[ ] Containers and VMs: run save-before-reinstall.sh before you reinstall (Docker/Podman volumes, VMs)

Restore later with:  drive-atlas reinstall restore "<this folder>"
`)
	b.WriteString(SystemText(u.System))
	return b.String()
}

// RestoreResult reports a restore.
type RestoreResult struct {
	Restored int      `json:"restored"`
	Present  int      `json:"present"`
	Kept     int      `json:"kept"`   // a different file was in the way; left alone
	Edited   int      `json:"edited"` // copies changed since the backup (plain folders)
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors,omitempty"`
}

// Restore copies a plain-folder reinstall backup back into the home folder.
// Files that are there already are left alone, even if they differ.
func Restore(backup, home string, progress func(done, total int, name string)) (RestoreResult, error) {
	return RestoreAny(backup, home, RestoreOptions{Progress: progress})
}

// Snap keeps a copy of each program's settings for every revision it keeps
// (~/snap/<name>/<revision>/); only the newest one, and common/, are needed.
func newestSnapRevisions(es []catalog.Entry) map[string]int {
	newest := map[string]int{}
	for _, e := range es {
		if name, rev, ok := snapRevision(e.Path); ok && rev > newest[name] {
			newest[name] = rev
		}
	}
	return newest
}

func snapRevision(rel string) (string, int, bool) {
	parts := strings.SplitN(rel, "/", 4)
	if len(parts) < 4 || parts[0] != "snap" {
		return "", 0, false
	}
	rev, err := strconv.Atoi(strings.TrimPrefix(parts[2], "x"))
	if err != nil {
		return "", 0, false
	}
	return parts[1], rev, true
}

func oldSnapRevision(rel string, newest map[string]int) bool {
	name, rev, ok := snapRevision(rel)
	return ok && rev < newest[name]
}
