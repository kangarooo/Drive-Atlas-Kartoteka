package protect

import (
	"path"
	"runtime"
	"sort"
	"strings"
)

// Location is a place where an operating system or a program keeps user
// data that is easy to forget before a reinstall. Paths are relative to the
// home folder, with "/" and "*" for any one folder name (versions, profile
// names). Paths starting with "/" or a drive letter are outside the home
// folder: they are shown, but must be copied by hand.
type Location struct {
	OS       string   // "windows", "darwin", "linux" or "" for all
	Category string   // browsers, mail, keys, photo, video, audio, design, office, notes, games, dev, system, chat
	Name     string   //
	Paths    []string //
	Advice   string   //
}

// Categories in the order they are shown.
var Categories = []struct{ ID, Name string }{
	{"browsers", "Web browsers"}, {"mail", "Mail and calendars"}, {"keys", "Passwords, keys and certificates"},
	{"photo", "Photo programs"}, {"video", "Video programs"}, {"audio", "Music and audio programs"},
	{"design", "Design and 3D"}, {"office", "Office"}, {"notes", "Notes, books and research"}, {"chat", "Chat and calls"},
	{"games", "Game saves"}, {"dev", "Developer tools"}, {"dotfiles", "Settings files (dotfiles)"}, {"system", "Desktop and system settings"},
}

const browserAdvice = "if sync is off (or you don't use one), copy the whole profile: bookmarks, saved passwords, extensions, open tabs"

// Locations is the knowledge base.
var Locations = []Location{
	// ---- browsers ----
	{"windows", "browsers", "Google Chrome profile", []string{"AppData/Local/Google/Chrome/User Data"}, browserAdvice},
	{"windows", "browsers", "Microsoft Edge profile", []string{"AppData/Local/Microsoft/Edge/User Data"}, browserAdvice},
	{"windows", "browsers", "Brave profile", []string{"AppData/Local/BraveSoftware/Brave-Browser/User Data"}, browserAdvice},
	{"windows", "browsers", "Vivaldi profile", []string{"AppData/Local/Vivaldi/User Data"}, browserAdvice},
	{"windows", "browsers", "Opera profile", []string{"AppData/Roaming/Opera Software"}, browserAdvice},
	{"windows", "browsers", "Firefox profile", []string{"AppData/Roaming/Mozilla/Firefox"}, browserAdvice + "; Firefox: copy the whole Profiles folder and profiles.ini"},
	{"darwin", "browsers", "Google Chrome profile", []string{"Library/Application Support/Google/Chrome"}, browserAdvice},
	{"darwin", "browsers", "Microsoft Edge profile", []string{"Library/Application Support/Microsoft Edge"}, browserAdvice},
	{"darwin", "browsers", "Brave profile", []string{"Library/Application Support/BraveSoftware/Brave-Browser"}, browserAdvice},
	{"darwin", "browsers", "Firefox profile", []string{"Library/Application Support/Firefox"}, browserAdvice},
	{"darwin", "browsers", "Safari bookmarks and history", []string{"Library/Safari"}, "or turn on Safari in iCloud"},
	{"linux", "browsers", "Google Chrome profile", []string{".config/google-chrome"}, browserAdvice},
	{"linux", "browsers", "Chromium profile", []string{".config/chromium", "snap/chromium/common/chromium"}, browserAdvice},
	{"linux", "browsers", "Brave profile", []string{".config/BraveSoftware/Brave-Browser"}, browserAdvice},
	{"linux", "browsers", "Microsoft Edge profile", []string{".config/microsoft-edge"}, browserAdvice},
	{"linux", "browsers", "Firefox profile", []string{".mozilla/firefox", "snap/firefox/common/.mozilla/firefox", ".var/app/org.mozilla.firefox/.mozilla/firefox"}, browserAdvice},

	// ---- mail ----
	{"", "mail", "Thunderbird mail", []string{".thunderbird", "AppData/Roaming/Thunderbird", "Library/Thunderbird", "snap/thunderbird/common/.thunderbird"}, "all mail, accounts and filters"},
	{"windows", "mail", "Outlook data files (.pst/.ost)", []string{"Documents/Outlook Files", "AppData/Local/Microsoft/Outlook"}, ".pst holds mail kept only on this computer; .ost is rebuilt from the server"},
	{"windows", "mail", "Outlook signatures and templates", []string{"AppData/Roaming/Microsoft/Signatures", "AppData/Roaming/Microsoft/Templates"}, ""},
	{"darwin", "mail", "Apple Mail", []string{"Library/Mail"}, "mail kept only on this Mac (On My Mac mailboxes)"},
	{"linux", "mail", "Evolution mail", []string{".local/share/evolution", ".config/evolution"}, ""},

	// ---- keys ----
	{"", "keys", "SSH keys", []string{".ssh"}, "server and GitHub keys – without them you are locked out"},
	{"", "keys", "GPG keys", []string{".gnupg", "AppData/Roaming/gnupg"}, "also export: gpg --export-secret-keys"},
	{"", "keys", "Password databases (KeePass)", []string{"*.kdbx", "Documents/*.kdbx"}, "and remember the master password"},
	{"windows", "keys", "Certificates, VPN and Wi-Fi", []string{"AppData/Roaming/Microsoft/SystemCertificates", "OpenVPN/config"}, "export personal certificates with certmgr.msc; Wi-Fi: netsh wlan export profile key=clear"},
	{"linux", "keys", "Keyrings and VPN", []string{".local/share/keyrings", ".cert", ".config/wireguard"}, "NetworkManager VPN/Wi-Fi are in /etc/NetworkManager/system-connections (root)"},
	{"darwin", "keys", "Keychains", []string{"Library/Keychains"}, "or turn on iCloud Keychain"},

	// ---- photo ----
	{"", "photo", "Adobe Lightroom Classic catalog", []string{"Pictures/Lightroom", "Pictures/Lightroom/*"}, "the .lrcat holds all edits and ratings; also its Previews.lrdata (can be rebuilt)"},
	{"windows", "photo", "Adobe Lightroom & Photoshop presets", []string{"AppData/Roaming/Adobe/CameraRaw", "AppData/Roaming/Adobe/Lightroom", "AppData/Roaming/Adobe/Adobe Photoshop *"}, "develop presets, profiles, actions, brushes"},
	{"darwin", "photo", "Adobe Lightroom & Photoshop presets", []string{"Library/Application Support/Adobe/CameraRaw", "Library/Application Support/Adobe/Lightroom", "Library/Preferences/Adobe Photoshop * Settings"}, ""},
	{"", "photo", "Capture One catalogs and sessions", []string{"Pictures/Capture One Catalog", "Pictures/Capture One Catalog/*", "Pictures/Capture One"}, "styles: AppData/Local/CaptureOne or Library/Application Support/Capture One"},
	{"darwin", "photo", "Apple Photos library", []string{"Pictures/Photos Library.photoslibrary"}, "unless every photo is in iCloud Photos (with ‘Download originals’)"},
	{"linux", "photo", "darktable library and styles", []string{".config/darktable"}, "library.db holds all edits; the XMP sidecars next to photos too"},
	{"", "photo", "digiKam database", []string{"Pictures/digikam4.db", "Pictures/recognition.db", ".local/share/digikam"}, ""},
	{"", "photo", "RawTherapee and GIMP settings", []string{".config/RawTherapee", ".config/GIMP", "AppData/Roaming/GIMP", "AppData/Local/RawTherapee"}, ""},

	// ---- video ----
	{"", "video", "Adobe Premiere Pro (per version)", []string{"Documents/Adobe/Premiere Pro/*", "Documents/Adobe/After Effects *"}, "workspaces, keyboard shortcuts, presets; projects are where you saved them"},
	{"windows", "video", "DaVinci Resolve database", []string{"AppData/Roaming/Blackmagic Design", "C:/ProgramData/Blackmagic Design/DaVinci Resolve/Support/Resolve Disk Database"}, "projects live in the database – export them (Project Manager → Export) before reinstalling"},
	{"darwin", "video", "DaVinci Resolve database", []string{"Library/Application Support/Blackmagic Design"}, "export projects first (Project Manager → Export)"},
	{"linux", "video", "DaVinci Resolve database", []string{".local/share/DaVinciResolve"}, "export projects first (Project Manager → Export)"},
	{"darwin", "video", "Final Cut Pro libraries", []string{"Movies/*.fcpbundle"}, ""},
	{"", "video", "OBS Studio scenes", []string{"AppData/Roaming/obs-studio", ".config/obs-studio", "Library/Application Support/obs-studio"}, "scenes, profiles, stream keys"},

	// ---- audio ----
	{"", "audio", "Ableton Live", []string{"Documents/Ableton", "Music/Ableton", "AppData/Roaming/Ableton", "Library/Preferences/Ableton"}, "User Library, presets, licences"},
	{"windows", "audio", "FL Studio", []string{"Documents/Image-Line"}, "projects, presets, recorded audio"},
	{"", "audio", "REAPER", []string{"AppData/Roaming/REAPER", "Library/Application Support/REAPER", ".config/REAPER"}, "configuration, scripts, themes"},
	{"darwin", "audio", "Logic Pro and GarageBand", []string{"Music/Audio Music Apps", "Music/Logic", "Music/GarageBand"}, ""},
	{"", "audio", "Native Instruments and Steinberg", []string{"Documents/Native Instruments", "Documents/Steinberg", "AppData/Roaming/Steinberg"}, "libraries are big – note where they are and re-download if possible"},

	// ---- design ----
	{"", "design", "Blender settings and add-ons", []string{"AppData/Roaming/Blender Foundation", ".config/blender", "Library/Application Support/Blender"}, ""},
	{"", "design", "Krita and Inkscape", []string{"AppData/Roaming/krita", ".local/share/krita", "AppData/Roaming/inkscape", ".config/inkscape"}, "brushes, palettes, extensions"},
	{"windows", "design", "Fonts you installed (per user)", []string{"AppData/Local/Microsoft/Windows/Fonts"}, "fonts installed for all users are in C:/Windows/Fonts"},
	{"darwin", "design", "Fonts you installed", []string{"Library/Fonts"}, ""},
	{"linux", "design", "Fonts you installed", []string{".local/share/fonts", ".fonts"}, ""},
	{"", "design", "SketchUp and AutoCAD", []string{"AppData/Roaming/SketchUp", "AppData/Roaming/Autodesk", "Documents/Autodesk"}, "templates, plugins, support files"},

	// ---- office ----
	{"windows", "office", "Office templates and custom dictionary", []string{"AppData/Roaming/Microsoft/Templates", "AppData/Roaming/Microsoft/UProof", "Documents/Custom Office Templates"}, ""},
	{"", "office", "LibreOffice profile", []string{"AppData/Roaming/LibreOffice", ".config/libreoffice", "Library/Application Support/LibreOffice"}, "templates, autocorrect, macros"},
	{"windows", "office", "Sticky Notes", []string{"AppData/Local/Packages/Microsoft.MicrosoftStickyNotes_*/LocalState"}, "or sign in so they sync"},

	// ---- notes / research ----
	{"", "notes", "Obsidian vaults and settings", []string{"AppData/Roaming/obsidian", ".config/obsidian", "Library/Application Support/obsidian"}, "the vaults themselves are the folders you chose"},
	{"", "notes", "Zotero library", []string{"Zotero"}, "zotero.sqlite + storage = all references and PDFs"},
	{"", "notes", "Calibre library", []string{"Calibre Library"}, ""},
	{"", "notes", "Joplin notes", []string{".config/joplin-desktop", "AppData/Roaming/Joplin"}, ""},

	// ---- chat ----
	{"", "chat", "Telegram Desktop session", []string{"AppData/Roaming/Telegram Desktop", ".local/share/TelegramDesktop"}, "only the login; messages are in the cloud"},
	{"", "chat", "Signal Desktop", []string{"AppData/Roaming/Signal", ".config/Signal", "Library/Application Support/Signal"}, "messages are only on your devices – link the new computer from your phone instead"},
	{"", "chat", "Zoom recordings", []string{"Documents/Zoom"}, ""},

	// ---- games ----
	{"windows", "games", "Game saves", []string{"Saved Games", "Documents/My Games", "AppData/LocalLow", "AppData/Roaming/.minecraft"}, "games without cloud saves keep progress here"},
	{"", "games", "Steam user data", []string{"C:/Program Files (x86)/Steam/userdata", ".local/share/Steam/userdata", "Library/Application Support/Steam/userdata"}, "local saves and settings; games themselves can be re-downloaded"},

	// ---- developer ----
	{"", "dev", "VS Code settings and snippets", []string{"AppData/Roaming/Code/User", ".config/Code/User", "Library/Application Support/Code/User"}, "or turn on Settings Sync"},
	{"", "dev", "JetBrains IDE settings", []string{"AppData/Roaming/JetBrains", ".config/JetBrains", "Library/Application Support/JetBrains"}, ""},
	{"", "dev", "Git and shell configuration", []string{".gitconfig", ".git-credentials", ".bashrc", ".zshrc", ".profile", ".bash_profile", ".config/fish", ".tmux.conf", ".vimrc", ".config/nvim"}, ""},
	{"", "dev", "Cloud and tool credentials", []string{".aws", ".kube", ".docker/config.json", ".config/gcloud", ".azure", ".npmrc", ".pypirc", ".netrc"}, "access keys – keep them encrypted"},
	{"", "dev", "Virtual machines", []string{"VirtualBox VMs", "Parallels", "vmware"}, "big; copy only the ones you need"},

	// ---- system ----
	{"", "system", "Desktop and Downloads", []string{"Desktop", "Downloads"}, "people often keep the only copy of something here"},
	{"windows", "system", "Windows Terminal, PowerShell profile", []string{"Documents/WindowsPowerShell", "Documents/PowerShell", "AppData/Local/Packages/Microsoft.WindowsTerminal_*/LocalState"}, ""},
	{"linux", "system", "Desktop settings", []string{".config/kdeglobals", ".config/plasma-org.kde.plasma.desktop-appletsrc", ".config/dconf", ".local/share/applications"}, "panels, shortcuts, launchers"},
	{"linux", "system", "Scheduled tasks (crontab)", []string{"/var/spool/cron/crontabs"}, "save yours with: crontab -l > my-crontab.txt"},
	{"darwin", "system", "Preferences", []string{"Library/Preferences"}, "settings of most Mac apps"},
}

// FoundLocation is a Location found on this computer.
type FoundLocation struct {
	Category string   `json:"category"`
	Name     string   `json:"name"`
	Paths    []string `json:"paths"` // matched paths, relative to home (or absolute outside it)
	Files    int      `json:"files"`
	Bytes    int64    `json:"bytes"`
	Outside  bool     `json:"outside,omitempty"` // outside the home folder: copy by hand
	Advice   string   `json:"advice,omitempty"`
}

func outside(p string) bool {
	return strings.HasPrefix(p, "/") || len(p) > 2 && p[1] == ':'
}

// match reports whether rel (a catalog path in the home folder) is the
// pattern or inside what it names. "*" stands for one path element.
func match(pattern, rel string) (string, bool) {
	pp := strings.Split(pattern, "/")
	rp := strings.Split(rel, "/")
	if len(rp) < len(pp) {
		return "", false
	}
	for i, p := range pp {
		if ok, _ := path.Match(p, rp[i]); !ok {
			return "", false
		}
	}
	return strings.Join(rp[:len(pp)], "/"), true
}

// FindLocations lists the known places that exist in the catalogued home
// folder (for this operating system), with their size.
func FindLocations(files []string, sizes []int64, goos string) []FoundLocation {
	if goos == "" {
		goos = runtime.GOOS
	}
	var out []FoundLocation
	for _, l := range Locations {
		if l.OS != "" && l.OS != goos {
			continue
		}
		f := FoundLocation{Category: l.Category, Name: l.Name, Advice: l.Advice}
		seen := map[string]bool{}
		for _, p := range l.Paths {
			if outside(p) {
				if goos == "windows" && !strings.HasPrefix(p, "/") || goos != "windows" && strings.HasPrefix(p, "/") {
					f.Paths = append(f.Paths, p)
					f.Outside = true
				}
				continue
			}
			for i, rel := range files {
				if cacheName(rel) {
					continue // caches aren't saved, so they don't count
				}
				if m, ok := match(p, rel); ok {
					if !seen[m] {
						seen[m] = true
						f.Paths = append(f.Paths, m)
					}
					f.Files++
					f.Bytes += sizes[i]
				}
			}
		}
		if f.Files > 0 {
			sort.Strings(f.Paths)
			out = append(out, f)
		}
	}
	return out
}

// InLocation reports whether a home-relative path belongs to a known place
// (so it is kept even when it lies in an area otherwise skipped as cache).
func InLocation(rel, goos string) bool {
	if goos == "" {
		goos = runtime.GOOS
	}
	for _, l := range Locations {
		if l.OS != "" && l.OS != goos {
			continue
		}
		for _, p := range l.Paths {
			if !outside(p) {
				if _, ok := match(p, rel); ok {
					return true
				}
			}
		}
	}
	return false
}

// AppDataArea is a folder where programs keep their data, with its
// sub-folders listed so you can see what might matter.
type AppDataArea struct {
	Path    string    `json:"path"`
	Folders []AppData `json:"folders"`
	Note    string    `json:"note"`
}

// AppData is one program's folder in an app-data area.
type AppData struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

func appDataAreas(goos string) []AppDataArea {
	switch goos {
	case "windows":
		return []AppDataArea{
			{Path: "AppData/Roaming", Note: "settings and data that programs expect to keep – usually worth saving"},
			{Path: "AppData/Local", Note: "mostly caches; some programs keep real data here (browsers, Outlook, Sticky Notes)"},
			{Path: "AppData/LocalLow", Note: "game saves and browser plug-ins"},
		}
	case "darwin":
		return []AppDataArea{
			{Path: "Library/Application Support", Note: "the data of most Mac apps"},
			{Path: "Library/Containers", Note: "data of App Store apps (sandboxed)"},
			{Path: "Library/Preferences", Note: "settings (.plist files)"},
		}
	}
	return []AppDataArea{
		{Path: ".config", Note: "program settings"},
		{Path: ".local/share", Note: "program data (mail, notes, games, keyrings)"},
		{Path: ".var/app", Note: "Flatpak apps' data"},
		{Path: "snap", Note: "Snap apps' data"},
	}
}

// AppDataOverview sums the app-data folders of the home folder per program.
func AppDataOverview(files []string, sizes []int64, goos string) []AppDataArea {
	if goos == "" {
		goos = runtime.GOOS
	}
	areas := appDataAreas(goos)
	for ai := range areas {
		a := &areas[ai]
		per := map[string]*AppData{}
		for i, rel := range files {
			if !strings.HasPrefix(rel, a.Path+"/") {
				continue
			}
			name, _, _ := strings.Cut(strings.TrimPrefix(rel, a.Path+"/"), "/")
			d := per[name]
			if d == nil {
				d = &AppData{Name: name}
				per[name] = d
			}
			d.Files++
			d.Bytes += sizes[i]
		}
		for _, d := range per {
			a.Folders = append(a.Folders, *d)
		}
		sort.Slice(a.Folders, func(i, j int) bool { return a.Folders[i].Bytes > a.Folders[j].Bytes })
	}
	return areas
}

// DotFiles lists the settings files and folders directly in a Linux or
// macOS home folder (".bashrc", ".config", …), with their size.
func DotFiles(files []string, sizes []int64) []AppData {
	per := map[string]*AppData{}
	for i, rel := range files {
		top, _, _ := strings.Cut(rel, "/")
		if !strings.HasPrefix(top, ".") || top == ".cache" || top == ".Trash" || top == ".local" && strings.HasPrefix(rel, ".local/share/Trash") {
			continue
		}
		d := per[top]
		if d == nil {
			d = &AppData{Name: top}
			per[top] = d
		}
		d.Files++
		d.Bytes += sizes[i]
	}
	out := make([]AppData, 0, len(per))
	for _, d := range per {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Education is what the reinstall check tells people, per operating system.
func Education(goos string) []string {
	if goos == "" {
		goos = runtime.GOOS
	}
	sys := map[string]string{
		"windows": "C:/Windows, C:/Program Files, C:/Program Files (x86) and C:/ProgramData",
		"darwin":  "/System, /Library, /Applications and /usr",
		"linux":   "/usr, /bin, /lib, /boot, /etc and /var",
	}[goos]
	return []string{
		"Most people keep their files in Documents, Pictures, Desktop and Downloads – but programs also keep data in hidden places (listed below). Look through them: they are easy to forget.",
		"Browsers: if you don't use sync (Chrome/Edge/Brave sign-in, Firefox account), copy the whole browser profile – bookmarks, saved passwords, extensions and open tabs are in it. Close the browser first.",
		"System folders (" + sys + ") don't need saving: programs are installed again, and copying them file by file doesn't make them work on a new system.",
		"To keep the whole system exactly as it is, make a disk image instead of copying files: Clonezilla (most options) or Rescuezilla (same engine, simpler window). Clonezilla can restore onto a smaller disk if the used space fits: shrink the partition first with GParted (on the same live USB), then restore in expert mode with -icds and -k1.",
		"Programs with their own database (Lightroom, Capture One, DaVinci Resolve, Outlook .pst, Thunderbird) must be closed while you back them up, or the copy may be damaged.",
		"Licences: deactivate paid programs (Adobe, Office, DxO, plug-ins) before reinstalling, or the new install may count as an extra computer.",
	}
}
