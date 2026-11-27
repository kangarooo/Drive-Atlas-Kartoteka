package protect

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Folders whose content can be downloaded or rebuilt again; they are left
// out of a reinstall backup.
var rebuildable = []string{
	".cache", "cache", "caches", "Cache", "Caches", "Code Cache", "GPUCache", "node_modules", ".npm", ".yarn", ".pnpm-store",
	".cargo/registry", ".rustup", ".gradle", ".m2", "go/pkg", ".local/share/Trash", ".Trash", "Trash", "snap",
	"Library/Caches", "AppData/Local/Temp", "AppData/Local/Packages", ".var/app", ".steam", "Steam",
	".local/share/Steam", ".wine", "VirtualBox VMs", ".vagrant.d", ".docker", ".minikube", ".android",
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

// Place is something worth checking before a reinstall.
type Place struct {
	Name   string `json:"name"`
	Path   string `json:"path"` // relative to the home folder
	Found  bool   `json:"found"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	Advice string `json:"advice"`
}

// places that hold keys, settings and mail – easy to forget, hard to rebuild.
func places() []Place {
	ps := []Place{
		{Name: "SSH keys", Path: ".ssh", Advice: "server and GitHub keys"},
		{Name: "GPG keys", Path: ".gnupg", Advice: "also export them: gpg --export-secret-keys"},
		{Name: "Thunderbird mail", Path: ".thunderbird", Advice: "mail, filters and accounts"},
		{Name: "Firefox profile", Path: ".mozilla/firefox", Advice: "bookmarks, saved passwords; or use Firefox sync"},
		{Name: "Chrome profile", Path: ".config/google-chrome", Advice: "or sign in to Chrome sync"},
		{Name: "Chromium profile", Path: ".config/chromium"},
		{Name: "Settings of programs", Path: ".config", Advice: "desktop and program settings"},
		{Name: "Fonts you added", Path: ".local/share/fonts"},
		{Name: "Lightroom catalogs", Path: "Pictures/Lightroom", Advice: "the .lrcat file holds all your edits"},
	}
	switch runtime.GOOS {
	case "darwin":
		ps = append(ps,
			Place{Name: "Mail", Path: "Library/Mail"},
			Place{Name: "Chrome profile", Path: "Library/Application Support/Google/Chrome"},
			Place{Name: "Firefox profile", Path: "Library/Application Support/Firefox"},
			Place{Name: "Fonts you added", Path: "Library/Fonts"},
			Place{Name: "Photos library", Path: "Pictures/Photos Library.photoslibrary", Advice: "or make sure iCloud Photos has everything"})
	case "windows":
		ps = append(ps,
			Place{Name: "Firefox profile", Path: "AppData/Roaming/Mozilla/Firefox"},
			Place{Name: "Chrome profile", Path: "AppData/Local/Google/Chrome/User Data"},
			Place{Name: "Thunderbird mail", Path: "AppData/Roaming/Thunderbird"},
			Place{Name: "Outlook data files", Path: "Documents/Outlook Files", Advice: ".pst files"},
			Place{Name: "Desktop", Path: "Desktop"})
	}
	return ps
}

// Unique is what lives only on this computer.
type Unique struct {
	DriveID  string        `json:"drive"`
	Folder   string        `json:"folder"` // the home folder
	Files    int           `json:"files"`
	Bytes    int64         `json:"bytes"`
	Skipped  int64         `json:"skipped"` // bytes in caches and other rebuildable folders
	Groups   []UniqueGroup `json:"groups"`  // by top-level folder
	Places   []Place       `json:"places"`
	KeyFiles []string      `json:"keyFiles,omitempty"` // password databases, wallets, licences
	Paths    []string      `json:"-"`
	Scanned  time.Time     `json:"scanned"`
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

// OnlyHere finds the files of this computer's home folder (as catalogued)
// that no other drive in the catalog holds – what a reinstall would lose.
func OnlyHere(store *catalog.Store, homeDrive catalog.Drive) (Unique, error) {
	es, err := store.Entries(homeDrive.ID)
	if err != nil {
		return Unique{}, err
	}
	elsewhere := map[string]bool{}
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
	u := Unique{DriveID: homeDrive.ID, Folder: homeDrive.Folder, Scanned: homeDrive.LastScan}
	groups := map[string]*UniqueGroup{}
	for _, e := range es {
		if e.IsDir || e.Size == 0 {
			continue
		}
		if rebuild(e.Path) {
			u.Skipped += e.Size
			continue
		}
		if elsewhere[fmt.Sprintf("%s:%d", strings.ToLower(e.Name()), e.Size)] || (e.Hash != "" && elsewhere["h:"+e.Hash]) {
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
	sizes := map[string][2]int64{}
	for _, e := range es {
		if e.IsDir {
			continue
		}
		for _, p := range places() {
			if strings.HasPrefix(e.Path, p.Path+"/") {
				s := sizes[p.Path]
				sizes[p.Path] = [2]int64{s[0] + 1, s[1] + e.Size}
			}
		}
	}
	seen := map[string]bool{}
	for _, p := range places() {
		if seen[p.Path] {
			continue
		}
		seen[p.Path] = true
		s := sizes[p.Path]
		p.Files, p.Bytes, p.Found = int(s[0]), s[1], s[0] > 0
		if !p.Found {
			if st, err := os.Stat(filepath.Join(homeDrive.Folder, filepath.FromSlash(p.Path))); err == nil && st.IsDir() {
				p.Found = true // there, though not catalogued (hidden files skipped?)
			}
		}
		u.Places = append(u.Places, p)
	}
	return u, nil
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
	b.WriteString("Check these too:\n")
	for _, p := range u.Places {
		mark := "[ ]"
		if !p.Found {
			mark = "[-]"
		}
		fmt.Fprintf(&b, "%s %s (~/%s)", mark, p.Name, p.Path)
		if p.Advice != "" {
			fmt.Fprintf(&b, " – %s", p.Advice)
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
[ ] Program list: INSTALLED-PROGRAMS.txt in this folder

Restore later with:  kart reinstall restore "<this folder>"
`)
	return b.String()
}

// RestoreResult reports a restore.
type RestoreResult struct {
	Restored int      `json:"restored"`
	Present  int      `json:"present"`
	Kept     int      `json:"kept"` // a different file was in the way; left alone
	Failed   int      `json:"failed"`
	Errors   []string `json:"errors,omitempty"`
}

// Restore copies a reinstall backup back into the home folder. Files that
// are there already are left alone, even if they differ.
func Restore(backup, home string, progress func(done, total int, name string)) (RestoreResult, error) {
	b, err := os.ReadFile(filepath.Join(backup, "manifest.json"))
	if err != nil {
		return RestoreResult{}, errors.New("no manifest.json there: give the folder made by `kart reinstall backup`")
	}
	var man Manifest
	if err := json.Unmarshal(b, &man); err != nil {
		return RestoreResult{}, err
	}
	rels := make([]string, 0, len(man.Files))
	for rel := range man.Files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	var res RestoreResult
	for i, rel := range rels {
		if strings.Contains(rel, "..") || path.IsAbs(rel) {
			res.Failed++
			continue
		}
		src := filepath.Join(backup, "home", filepath.FromSlash(rel))
		sum, err := hashFile(src)
		if err != nil || sum != man.Files[rel] {
			res.Failed++
			res.Errors = append(res.Errors, rel+": the backup copy is missing or damaged")
			continue
		}
		st, err := copyVerified(src, filepath.Join(home, filepath.FromSlash(rel)), sum)
		switch {
		case err != nil && strings.Contains(err.Error(), "different file"):
			res.Kept++
		case err != nil:
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
		case st == "already there":
			res.Present++
		default:
			res.Restored++
		}
		if progress != nil {
			progress(i+1, len(rels), rel)
		}
	}
	return res, nil
}
