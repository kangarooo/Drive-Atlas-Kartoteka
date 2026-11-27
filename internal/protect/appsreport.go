package protect

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
)

// ---------- more places programs keep data (outside AppData too) ----------

func init() {
	Locations = append(Locations, []Location{
		// Adobe keeps per-version folders in Documents as well as in AppData / Library.
		{"", "video", "Adobe After Effects (per version)", []string{"Documents/Adobe/After Effects *", "AppData/Roaming/Adobe/After Effects", "Library/Preferences/Adobe/After Effects"}, "workspaces, shortcuts, scripts, presets"},
		{"", "video", "Adobe Media Encoder presets", []string{"Documents/Adobe/Adobe Media Encoder", "Documents/Adobe/Adobe Media Encoder/*"}, "export presets and watch folders"},
		{"", "audio", "Adobe Audition", []string{"Documents/Adobe/Audition", "AppData/Roaming/Adobe/Audition", "Library/Application Support/Adobe/Audition"}, "presets and workspaces"},
		{"", "design", "Adobe Illustrator settings", []string{"AppData/Roaming/Adobe/Adobe Illustrator *", "Library/Preferences/Adobe Illustrator * Settings"}, "workspaces, swatches, brushes"},
		{"", "design", "Adobe InDesign settings", []string{"AppData/Roaming/Adobe/InDesign", "Library/Preferences/Adobe InDesign"}, ""},
		{"", "photo", "Adobe Bridge settings", []string{"AppData/Roaming/Adobe/Bridge *", "Library/Application Support/Adobe/Bridge *"}, "collections, keywords, workspaces"},
		{"", "office", "Adobe Acrobat settings", []string{"AppData/Roaming/Adobe/Acrobat", "Library/Preferences/Adobe/Acrobat"}, "stamps, signatures"},
		{"", "photo", "Adobe Photoshop (per version)", []string{"AppData/Roaming/Adobe/Adobe Photoshop *", "Library/Preferences/Adobe Photoshop * Settings", "Documents/Adobe/Photoshop *"}, "actions, brushes, workspaces – also export them in Photoshop"},
		{"", "photo", "Affinity Photo / Designer", []string{"AppData/Roaming/Affinity", "Library/Containers/com.seriflabs.*"}, "presets, brushes, styles"},
		{"", "photo", "DxO PhotoLab and Luminar", []string{"AppData/Local/DxO", "Library/Application Support/DxO*", "AppData/Roaming/Luminar*", "Pictures/Luminar*"}, "databases with edits, presets"},
		{"", "video", "Kdenlive and Shotcut", []string{".config/kdenliverc", ".local/share/kdenlive", "AppData/Roaming/kdenlive", "AppData/Roaming/Meltytech", ".local/share/Meltytech", "Library/Application Support/Meltytech"}, "profiles, effects, render presets"},
		{"", "video", "HandBrake presets", []string{"AppData/Roaming/HandBrake", ".config/ghb", "Library/Application Support/HandBrake"}, ""},
		{"", "audio", "Audacity", []string{"AppData/Roaming/audacity", ".config/audacity", ".audacity-data", "Library/Application Support/audacity"}, "macros, presets, plug-in settings"},
		{"", "audio", "MuseScore scores", []string{"Documents/MuseScore*"}, "scores, styles, plug-ins"},
		{"", "design", "Unity and Unreal projects", []string{"Documents/Unreal Projects", "AppData/Roaming/Unity", "AppData/LocalLow/Unity"}, "projects are where you saved them"},
		{"", "design", "3D printing slicers", []string{"AppData/Roaming/PrusaSlicer", "AppData/Roaming/cura", ".config/PrusaSlicer", ".local/share/cura", "Library/Application Support/PrusaSlicer"}, "printer and filament profiles"},
		{"", "dev", "Arduino sketches and boards", []string{"Documents/Arduino", ".arduino15", "AppData/Local/Arduino15", "Library/Arduino15"}, ""},
		{"", "dev", "Visual Studio settings", []string{"Documents/Visual Studio *"}, "templates, code snippets, settings export"},
		{"", "dev", "Notepad++, FileZilla and WinSCP", []string{"AppData/Roaming/Notepad++", "AppData/Roaming/FileZilla", ".config/filezilla", "AppData/Roaming/WinSCP.ini"}, "FileZilla Site Manager has your server logins"},
		{"", "keys", "KeePassXC settings", []string{"AppData/Roaming/KeePassXC", ".config/keepassxc", "Library/Application Support/KeePassXC"}, "the .kdbx database is where you saved it"},
		{"", "notes", "Anki flashcards", []string{"AppData/Roaming/Anki2", ".local/share/Anki2", "Library/Application Support/Anki2"}, "collections not synced to AnkiWeb live only here"},
		{"", "office", "OneNote notebooks on this computer", []string{"Documents/OneNote Notebooks"}, "unless they are in OneDrive"},
		{"", "chat", "WhatsApp Desktop", []string{"AppData/Local/Packages/5319275A.WhatsAppDesktop_*"}, "chats come back from the phone; files sent may be only here"},
		{"", "games", "Electronic Arts and Sims saves", []string{"Documents/Electronic Arts"}, "Sims households, mods, screenshots"},
		{"", "games", "Minecraft worlds", []string{".minecraft", "Library/Application Support/minecraft"}, "saves/ holds your worlds"},
		// Linux: app managers, containers, clusters, VMs, desktop
		{"linux", "system", "Snap settings (per program)", []string{"snap/*"}, "~/snap/<name> keeps each snap's settings; the newest revision is saved"},
		{"linux", "system", "Flatpak permissions (Flatseal) and settings", []string{".local/share/flatpak/overrides", ".var/app/*/config", ".var/app/*/data"}, "~/.var/app/<id> keeps each Flatpak's settings – also apps from Bazaar, GNOME Software and Discover"},
		{"linux", "system", "Bazaar app store settings", []string{".var/app/io.github.kolunmi.Bazaar/config", ".config/bazaar"}, ""},
		{"linux", "system", "AppImage launchers", []string{"Applications", "AppImages", ".local/share/applications"}, "AppImages are single files – kept if they are in your home folder"},
		{"linux", "system", "Services and autostart you set up", []string{".config/systemd/user", ".config/autostart", ".config/environment.d"}, "user services (systemctl --user) and programs that start at login"},
		{"linux", "system", "GNOME extensions and settings", []string{".local/share/gnome-shell/extensions", ".config/dconf/user", ".config/gtk-3.0", ".config/gtk-4.0", ".config/monitors.xml"}, "also export with: dconf dump / > gnome-settings.ini"},
		{"linux", "system", "KDE Plasma settings", []string{".config/kwinrc", ".config/kglobalshortcutsrc", ".config/plasmashellrc", ".local/share/plasma", ".local/share/konsole", ".config/dolphinrc"}, ""},
		{"", "dev", "Docker settings and contexts", []string{".docker/config.json", ".docker/contexts", ".docker/daemon.json", "Library/Group Containers/group.com.docker"}, "config.json may hold registry logins. Volumes are outside the home folder: see the export script"},
		{"linux", "dev", "Podman settings and rootless volumes", []string{".config/containers", ".local/share/containers/storage/volumes"}, "images download again; volumes hold your data"},
		{"", "dev", "Kubernetes and Helm", []string{".kube/config", ".kube/kubectx", ".config/helm", ".local/share/helm", ".minikube/profiles", ".minikube/config", ".config/k9s", ".config/kind"}, "cluster connections and repos; workloads stay in the cluster – keep your manifests"},
		{"linux", "dev", "Distrobox and Toolbox", []string{".config/distrobox", ".distroboxrc", ".config/toolbox"}, "the containers themselves are not kept – note what you installed in them"},
		{"linux", "dev", "Virtual machines (libvirt, GNOME Boxes, VirtualBox)", []string{".config/libvirt", ".local/share/libvirt/images", ".local/share/gnome-boxes", ".config/VirtualBox"}, "disk images are big; system VMs are in /var/lib/libvirt/images (sudo)"},
		{"linux", "dev", "Language tool settings", []string{".config/pip", ".pip", ".config/pipx", ".cargo/config.toml", ".cargo/credentials.toml", ".npmrc", ".yarnrc", ".config/nix", ".config/home-manager", ".nix-channels"}, "the tools install again with the reinstall script"},
		{"", "system", "qBittorrent and VLC", []string{"AppData/Roaming/qBittorrent", ".config/qBittorrent", ".local/share/qBittorrent", "AppData/Roaming/vlc", ".config/vlc"}, "torrent list, playlists"},
	}...)
}

// locationApps links knowledge-base entries to installed programs: an entry
// belongs to an app whose name or id contains one of the words.
var locationApps = map[string][]string{
	"Google Chrome profile": {"googlechrome", "chrome"}, "Microsoft Edge profile": {"microsoftedge"},
	"Brave profile": {"brave"}, "Vivaldi profile": {"vivaldi"}, "Opera profile": {"opera"},
	"Firefox profile": {"firefox"}, "Chromium profile": {"chromium"}, "Safari bookmarks and history": {"safari"},
	"Thunderbird mail": {"thunderbird"}, "Outlook data files (.pst/.ost)": {"outlook", "microsoftoffice", "microsoft365", "office16"},
	"Outlook signatures and templates": {"outlook", "microsoftoffice", "microsoft365"}, "Apple Mail": {"mail"},
	"Evolution mail": {"evolution"}, "GPG keys": {"gnupg", "gpg4win", "gpgtools"}, "Password databases (KeePass)": {"keepass"},
	"Adobe Lightroom Classic catalog": {"lightroom"}, "Adobe Lightroom & Photoshop presets": {"lightroom", "photoshop", "camera raw"},
	"Capture One catalogs and sessions": {"captureone"}, "Apple Photos library": {"photos"}, "darktable library and styles": {"darktable"},
	"digiKam database": {"digikam"}, "RawTherapee and GIMP settings": {"rawtherapee", "gimp"},
	"Adobe Premiere Pro (per version)": {"premiere"}, "DaVinci Resolve database": {"davinci", "resolve"},
	"Final Cut Pro libraries": {"finalcut"}, "OBS Studio scenes": {"obs"},
	"Ableton Live": {"ableton"}, "FL Studio": {"flstudio", "imageline"}, "REAPER": {"reaper"},
	"Logic Pro and GarageBand": {"logicpro", "garageband"}, "Native Instruments and Steinberg": {"nativeinstruments", "kontakt", "steinberg", "cubase", "nuendo"},
	"Blender settings and add-ons": {"blender"}, "Krita and Inkscape": {"krita", "inkscape"},
	"SketchUp and AutoCAD": {"sketchup", "autocad", "autodesk"}, "Office templates and custom dictionary": {"microsoftoffice", "microsoft365", "word", "office16"},
	"LibreOffice profile": {"libreoffice"}, "Sticky Notes": {"stickynotes"}, "Obsidian vaults and settings": {"obsidian"},
	"Zotero library": {"zotero"}, "Calibre library": {"calibre"}, "Joplin notes": {"joplin"},
	"Telegram Desktop session": {"telegram"}, "Signal Desktop": {"signal"}, "Zoom recordings": {"zoom"},
	"Steam user data": {"steam"}, "VS Code settings and snippets": {"visualstudiocode", "vscode", "code"},
	"JetBrains IDE settings":            {"jetbrains", "intellij", "pycharm", "webstorm", "goland", "phpstorm", "rider", "clion"},
	"Virtual machines":                  {"virtualbox", "vmware", "parallels"},
	"Adobe After Effects (per version)": {"aftereffects"}, "Adobe Media Encoder presets": {"mediaencoder"},
	"Adobe Audition": {"audition"}, "Adobe Illustrator settings": {"illustrator"}, "Adobe InDesign settings": {"indesign"},
	"Adobe Bridge settings": {"bridge"}, "Adobe Acrobat settings": {"acrobat"}, "Adobe Photoshop (per version)": {"photoshop"},
	"Affinity Photo / Designer": {"affinity"}, "DxO PhotoLab and Luminar": {"dxo", "photolab", "luminar"},
	"Kdenlive and Shotcut": {"kdenlive", "shotcut"}, "HandBrake presets": {"handbrake"}, "Audacity": {"audacity"},
	"MuseScore scores": {"musescore"}, "Unity and Unreal projects": {"unity", "unreal", "epicgames"},
	"3D printing slicers": {"prusaslicer", "cura"}, "Arduino sketches and boards": {"arduino"},
	"Visual Studio settings":          {"visualstudio2", "visualstudiocommunity", "visualstudioprofessional", "visualstudioenterprise"},
	"Notepad++, FileZilla and WinSCP": {"notepad", "filezilla", "winscp"}, "KeePassXC settings": {"keepassxc"},
	"Anki flashcards": {"anki"}, "OneNote notebooks on this computer": {"onenote"}, "WhatsApp Desktop": {"whatsapp"},
	"Electronic Arts and Sims saves": {"sims", "electronicarts", "eaapp"}, "Minecraft worlds": {"minecraft"},
	"qBittorrent and VLC":       {"qbittorrent", "vlc"},
	"Bazaar app store settings": {"bazaar"}, "Docker settings and contexts": {"docker"},
	"Podman settings and rootless volumes": {"podman"}, "Kubernetes and Helm": {"kubernetes", "kubectl", "helm", "minikube", "kind", "k9s"},
	"Distrobox and Toolbox": {"distrobox", "toolbox"}, "Virtual machines (libvirt, GNOME Boxes, VirtualBox)": {"libvirt", "virtualbox", "gnomeboxes", "virtmanager", "qemu"},
	"Language tool settings": {"pipx", "cargo", "npm", "nix"},
}

func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// appKeys are the normalised names an app's data folders may have.
func appKeys(a apps.App) []string {
	var keys []string
	add := func(s string) {
		if k := norm(s); len(k) >= 3 {
			keys = append(keys, k)
		}
	}
	name := a.Name
	// "Adobe Premiere Pro 2024 (64-bit)" → "Adobe Premiere Pro"
	for _, cut := range []string{" (", " - ", " version ", " v", " x64", " x86"} {
		if i := strings.Index(strings.ToLower(name), cut); i > 0 {
			name = name[:i]
		}
	}
	name = strings.TrimRightFunc(name, func(r rune) bool { return r >= '0' && r <= '9' || r == '.' || r == ' ' })
	add(name)
	if a.ID != "" {
		add(a.ID)
		parts := strings.FieldsFunc(a.ID, func(r rune) bool { return r == '.' || r == '_' || r == '-' })
		if len(parts) > 1 {
			add(parts[len(parts)-1])
		}
	}
	return keys
}

// Folders named after a company or a technical area hold many programs'
// data, so they are never matched to one app as a whole.
var sharedFolders = map[string]bool{"microsoft": true, "google": true, "adobe": true, "apple": true, "mozilla": true,
	"packages": true, "programs": true, "temp": true, "local": true, "share": true, "applications": true, "autostart": true,
	"fontconfig": true, "dconf": true, "systemd": true, "pulse": true, "gtk30": true, "gtk40": true, "icons": true,
	"recentlyused": true, "trash": true, "keyrings": true, "nvidia": true, "intel": true, "jetbrains": true, "blackmagicdesign": true,
	"crashpad": true, "crashreporter": true, "cache": true, "caches": true, "logs": true, "preferences": true, "containers": true}

type agg struct {
	files, saved int
	bytes        int64
}

// candidateFolders lists the folders where programs keep data in the
// catalogued home folder: the sub-folders of the app-data areas (one level
// deeper under company folders like AppData/Roaming/Adobe), Documents
// folders, and hidden folders at the top of the home folder.
func candidateFolders(dirs map[string]agg, goos string) []string {
	var out []string
	areas := []string{"Documents"}
	for _, a := range appDataAreas(goos) {
		areas = append(areas, a.Path)
	}
	if goos == "darwin" {
		areas = append(areas, "Library/Group Containers")
	}
	for d := range dirs {
		parent := path.Dir(d)
		for _, a := range areas {
			if parent == a {
				out = append(out, d)
			} else if grand := path.Dir(parent); grand == a && sharedFolders[norm(path.Base(parent))] {
				out = append(out, d) // e.g. AppData/Roaming/Adobe/Lightroom, Documents/Adobe/Premiere Pro
			}
		}
		if goos != "windows" && parent == "." && strings.HasPrefix(d, ".") && d != ".cache" && d != ".local" && d != ".config" && d != ".var" {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

func folderMatches(folder string, keys []string) bool {
	f := norm(path.Base(strings.TrimSuffix(folder, ".plist")))
	if len(f) < 3 || sharedFolders[f] {
		return false
	}
	// "Adobe/Premiere Pro" also reads as "adobepremierepro".
	withParent := ""
	if parent := norm(path.Base(path.Dir(folder))); sharedFolders[parent] {
		withParent = parent + f
	}
	for _, k := range keys {
		if f == k || withParent == k || withParent != "" && len(k) >= 5 && strings.HasPrefix(withParent, k) {
			return true
		}
		short, long := f, k
		if len(short) > len(long) {
			short, long = long, short
		}
		if len(short) >= 5 && strings.HasPrefix(long, short) {
			return true
		}
	}
	return false
}

// WithApps adds the installed programs to u, each with the folders where it
// keeps data and whether the backup u describes saves them.
func WithApps(store *catalog.Store, u Unique, list []apps.App, goos string) Unique {
	if goos == "" {
		goos = runtime.GOOS
	}
	es, _ := store.Entries(u.DriveID)
	saved := map[string]bool{}
	for _, p := range u.Paths {
		saved[p] = true
	}
	for _, p := range u.Covered {
		saved[p] = true
	}
	// Sum files, bytes and saved files for every folder (and file) path.
	dirs := map[string]agg{}
	var files []string
	var sizes []int64
	for _, e := range es {
		if e.IsDir {
			if _, ok := dirs[e.Path]; !ok {
				dirs[e.Path] = agg{}
			}
			continue
		}
		files = append(files, e.Path)
		sizes = append(sizes, e.Size)
		if cacheName(e.Path) {
			continue
		}
		s := 0
		if saved[e.Path] {
			s = 1
		}
		for p := e.Path; p != "." && p != "/" && p != ""; p = path.Dir(p) {
			g := dirs[p]
			g.files++
			g.bytes += e.Size
			g.saved += s
			dirs[p] = g
		}
	}
	found := FindLocations(files, sizes, goos)
	cands := candidateFolders(dirs, goos)

	out := make([]apps.App, 0, len(list))
	for _, a := range list {
		keyText := norm(a.Name + " " + a.ID + " " + a.Source)
		seen := map[string]bool{}
		addData := func(p string, known, advice string, outside bool) {
			if seen[p] {
				return
			}
			// A folder inside one already listed is counted there.
			for q := range seen {
				if strings.HasPrefix(p, q+"/") {
					return
				}
			}
			seen[p] = true
			d := apps.Data{Path: p, Known: known, Advice: advice, Outside: outside}
			if !outside {
				g := dirs[p]
				d.Files, d.Bytes, d.Saved = g.files, g.bytes, g.saved
			}
			a.Data = append(a.Data, d)
		}
		for _, l := range found {
			if a.Kind == "container" || a.Kind == "volume" || a.Kind == "image" {
				break
			}
			for _, w := range locationApps[l.Name] {
				if wordMatches(a, keyText, norm(w)) {
					for _, p := range l.Paths {
						addData(p, l.Name, l.Advice, outside(p))
					}
					break
				}
			}
		}
		keys := appKeys(a)
		for _, c := range cands {
			if folderMatches(c, keys) && dirs[c].files > 0 {
				addData(c, "", "", false)
			}
		}
		if (a.Kind == "volume" || a.Kind == "vm" || a.Kind == "cluster") && a.Location != "" {
			home := strings.TrimSuffix(filepath.ToSlash(u.Folder), "/")
			loc := filepath.ToSlash(a.Location)
			if rel, ok := strings.CutPrefix(loc, home+"/"); ok && home != "" {
				if dirs[rel].files > 0 {
					addData(rel, "", "", false)
				}
			} else {
				addData(loc, "", a.Note, true)
			}
		}
		switch a.Source {
		case "flatpak":
			if p := ".var/app/" + a.ID; dirs[p].files > 0 {
				addData(p, "", "", false)
			}
		case "snap":
			if p := "snap/" + a.ID; dirs[p].files > 0 {
				addData(p, "", "", false)
			}
		case "mac app":
			for _, p := range []string{"Library/Containers/" + a.ID, "Library/Preferences/" + a.ID + ".plist", "Library/Application Support/" + a.ID} {
				if a.ID != "" && dirs[p].files > 0 {
					addData(p, "", "", false)
				}
			}
		case "store":
			if a.ID != "" {
				if p := "AppData/Local/Packages/" + a.ID; dirs[p].files > 0 {
					addData(p, "", "", false)
				}
			}
		}
		sort.Slice(a.Data, func(i, j int) bool { return a.Data[i].Path < a.Data[j].Path })
		// A folder inside another listed one is already counted there.
		kept := a.Data[:0]
		for _, d := range a.Data {
			if n := len(kept); n > 0 && !d.Outside && strings.HasPrefix(d.Path, kept[n-1].Path+"/") {
				if kept[n-1].Advice == "" {
					kept[n-1].Advice, kept[n-1].Known = d.Advice, d.Known
				}
				continue
			}
			kept = append(kept, d)
		}
		a.Data = kept
		a.Status = status(a.Data)
		out = append(out, a)
	}
	u.Apps = out
	return u
}

// wordMatches says whether a knowledge-base word names this app: short words
// must be the start of its name or its source, so "nix" is not found in "Phoenix".
func wordMatches(a apps.App, keyText, w string) bool {
	if w == "" {
		return false
	}
	if len(w) >= 6 {
		return strings.Contains(keyText, w)
	}
	return strings.HasPrefix(norm(a.Name), w) || norm(a.Source) == w || strings.HasPrefix(norm(a.ID), w)
}

func status(ds []apps.Data) string {
	if len(ds) == 0 {
		return "no data"
	}
	files, saved, outsideOnly := 0, 0, true
	for _, d := range ds {
		if !d.Outside {
			outsideOnly = false
		}
		files += d.Files
		saved += d.Saved
	}
	switch {
	case outsideOnly:
		return "copy by hand"
	case files == 0:
		return "no data"
	case saved >= files:
		return "saved"
	case saved == 0:
		return "not saved"
	}
	return "partly"
}

// Mark is the checkmark shown for a status.
func Mark(status string) string {
	switch status {
	case "saved":
		return "✓"
	case "partly":
		return "◐"
	case "not saved":
		return "✗"
	case "copy by hand":
		return "!"
	}
	return "–"
}

// ---------- backup choices: whole disk, home folder, main folders, only here ----------

// Choice is one way to back up before a reinstall, with its size.
type Choice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Bytes       int64  `json:"bytes"`
	Files       int    `json:"files,omitempty"`
	Note        string `json:"note"`
	Recommended bool   `json:"recommended,omitempty"`
}

func choices(u Unique, home catalog.Drive) []Choice {
	var cs []Choice
	vol := drives.FolderVolume(home.Folder)
	if vol.Capacity > 0 && vol.Capacity >= vol.Free {
		used := int64(vol.Capacity - vol.Free)
		cs = append(cs, Choice{ID: "disk", Name: "Whole disk (image)", Bytes: used,
			Note: "everything on " + vol.Display() + ", the system and programs too – only useful to go back to exactly this state; programs are better installed fresh"})
	}
	cs = append(cs,
		Choice{ID: "home", Name: "Whole home folder", Bytes: u.home, Files: u.homeN,
			Note: "all your files including caches and temporary files, which rebuild themselves"},
		Choice{ID: "main", Name: "Main folders + app data (all your files, no caches)", Bytes: u.all, Files: u.allN,
			Note: "Documents, Pictures, Desktop… and the settings and data of your programs. Safe if other drives might be lost"},
		Choice{ID: "unique", Name: "Only what no other drive has", Bytes: u.all - u.Elsewhere, Files: u.allN - len(u.Covered),
			Note: "the same, minus files already safe on your other catalogued drives – the smallest backup"},
	)
	// Recommend the smallest choice that still saves everything that matters:
	// "unique" when other drives hold a real part of the files, else "main".
	rec := "main"
	if u.Elsewhere > 0 && u.all > 0 && float64(u.Elsewhere)/float64(u.all) > 0.05 {
		rec = "unique"
	}
	for i := range cs {
		cs[i].Recommended = cs[i].ID == rec
	}
	return cs
}

// ChoicesText explains the choices with their sizes and the differences.
func ChoicesText(cs []Choice) string {
	var b strings.Builder
	var main int64
	for _, c := range cs {
		if c.ID == "main" {
			main = c.Bytes
		}
	}
	for _, c := range cs {
		mark := "  "
		if c.Recommended {
			mark = "→ "
		}
		diff := ""
		if main > 0 && c.ID != "main" {
			d := c.Bytes - main
			if d > 0 {
				diff = fmt.Sprintf(" (%s more than main folders)", format.Size(d))
			} else if d < 0 {
				diff = fmt.Sprintf(" (%s less than main folders)", format.Size(-d))
			}
		}
		fmt.Fprintf(&b, "%s%-52s %10s%s\n     %s\n", mark, c.Name, format.Size(c.Bytes), diff, c.Note)
	}
	return b.String()
}

// ---------- installed-apps files kept with the backup ----------

// Group says which list an app belongs to: "user" (programs the person
// installed), "env" (containers, volumes, VMs, clusters) or "system".
func Group(a apps.App) string {
	switch {
	case a.System:
		return "system"
	case a.Kind == "container" || a.Kind == "volume" || a.Kind == "vm" || a.Kind == "cluster":
		return "env"
	}
	return "user"
}

var groupTitles = map[string]string{"user": "Programs you installed", "env": "Containers, volumes, virtual machines and clusters", "system": "System programs, libraries and runtimes"}

func dataFound(a apps.App) bool {
	for _, d := range a.Data {
		if d.Files > 0 || d.Outside {
			return true
		}
	}
	return false
}

// AppsText is a readable table of the installed apps with checkmarks, in
// three parts; the system part only when withSystem is set (it is long).
func AppsText(as []apps.App, withSystem bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Installed programs – made by Drive Atlas on %s\n", time.Now().Format("2006-01-02 15:04"))
	b.WriteString("Saved: ✓ data saved  ◐ partly  ✗ not saved  ! copy by hand (outside the home folder)  – no data found\n")
	b.WriteString("Cfg: ✓ its settings/data folders were found    Again: ✓ a command to install it again is in reinstall-apps.sh\n")
	counts := map[string]int{}
	for _, a := range as {
		counts[Group(a)]++
	}
	for _, g := range []string{"user", "env", "system"} {
		if counts[g] == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%s (%d)\n", groupTitles[g], counts[g])
		if g == "system" && !withSystem {
			b.WriteString("  (not listed – add --system; they come with the new system or with the programs above)\n")
			continue
		}
		fmt.Fprintf(&b, "Saved Cfg Again  %-38s %-18s %-11s %9s  %-10s %s\n", "Program", "Version", "Installed", "Size", "From", "Data")
		for _, a := range as {
			if Group(a) != g {
				continue
			}
			when := ""
			if !a.Installed.IsZero() {
				when = a.Installed.Format("2006-01-02")
				if a.DateKind == "updated" {
					when += "*"
				}
			}
			size := ""
			if a.Size > 0 {
				size = format.Size(a.Size)
			}
			var data int64
			for _, d := range a.Data {
				data += d.Bytes
			}
			dataText := ""
			if len(a.Data) > 0 {
				dataText = format.Size(data) + " in " + a.Data[0].Path
				if len(a.Data) > 1 {
					dataText += fmt.Sprintf(" +%d more", len(a.Data)-1)
				}
			}
			cfg, again := "–", "–"
			if dataFound(a) {
				cfg = "✓"
			}
			if a.Reinstall != "" {
				again = "✓"
			}
			fmt.Fprintf(&b, "  %s    %s    %s   %-38s %-18s %-11s %9s  %-10s %s\n", Mark(a.Status), cfg, again, format.Fit(a.Name, 38), format.Fit(a.Version, 18),
				when, size, format.Fit(a.Source, 10), dataText)
			for _, d := range a.Data {
				if d.Outside {
					fmt.Fprintf(&b, "                 ! %s – outside the home folder, copy it by hand\n", d.Path)
				}
			}
		}
	}
	b.WriteString("\n* date of the last update; the first install date isn't recorded for this program.\n")
	return b.String()
}

// AppsCSV is the same as a spreadsheet: one row per program and data folder.
func AppsCSV(as []apps.App) string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"Group", "Saved", "Status", "Settings found", "Program", "Version", "Installed", "Date is", "Size (MB)", "Source", "Kind",
		"Publisher", "Install again with", "Data folder", "Data files", "Data saved", "Data (MB)", "Note"})
	mb := func(n int64) string {
		if n == 0 {
			return ""
		}
		return fmt.Sprintf("%.1f", float64(n)/(1<<20))
	}
	for _, a := range as {
		when := ""
		if !a.Installed.IsZero() {
			when = a.Installed.Format("2006-01-02")
		}
		found := "no"
		if dataFound(a) {
			found = "yes"
		}
		base := []string{groupTitles[Group(a)], Mark(a.Status), a.Status, found, a.Name, a.Version, when, a.DateKind, mb(a.Size), a.Source, a.Kind, a.Publisher, a.Reinstall}
		if len(a.Data) == 0 {
			_ = w.Write(append(base, "", "", "", "", a.Note))
			continue
		}
		for _, d := range a.Data {
			note := d.Advice
			if d.Outside {
				note = "outside the home folder – copy by hand. " + note
			}
			if note == "" {
				note = a.Note
			}
			_ = w.Write(append(append([]string{}, base...), d.Path, fmt.Sprint(d.Files), fmt.Sprint(d.Saved), mb(d.Bytes), strings.TrimSpace(note)))
		}
	}
	w.Flush()
	return buf.String()
}

// writeAppFiles keeps the installed-programs list, as text, CSV and JSON,
// next to a reinstall backup.
func writeAppFiles(dir string, u Unique) {
	if len(u.Apps) == 0 {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "INSTALLED-APPS.txt"), []byte(AppsText(u.Apps, true)), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "installed-apps.csv"), []byte(AppsCSV(u.Apps)), 0o644)
	if b, err := json.MarshalIndent(u.Apps, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "installed-apps.json"), b, 0o644)
	}
}
