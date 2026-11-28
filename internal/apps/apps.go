// Package apps lists the programs installed on this computer – name,
// version, when they were installed, how big they are and where they came
// from – so a reinstall backup can say what to install again and whether
// each program's data was saved.
//
// Every source is read with the system's own tools or files; one that is
// missing or fails is skipped, so the list is as complete as the computer
// allows and never stops a backup.
package apps

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/btime"
)

// App is one installed program.
type App struct {
	Name      string    `json:"name"`
	ID        string    `json:"id,omitempty"`      // package name, bundle id, Flatpak id…
	Version   string    `json:"version,omitempty"` //
	Source    string    `json:"source"`            // apt, rpm, pacman, snap, flatpak, appimage, mac app, homebrew, windows, store
	Publisher string    `json:"publisher,omitempty"`
	Installed time.Time `json:"installed,omitempty"`
	DateKind  string    `json:"dateKind,omitempty"`  // "installed" or "updated" (when only the last update is known)
	Size      int64     `json:"size,omitempty"`      // bytes on disk, 0 = unknown
	Location  string    `json:"location,omitempty"`  // where the program itself is
	Kind      string    `json:"kind,omitempty"`      // "" (a program), runtime, tool, container, volume, image, vm, cluster
	System    bool      `json:"system,omitempty"`    // came with the system or was pulled in by another program
	Reinstall string    `json:"reinstall,omitempty"` // command that installs it again on the new system
	Note      string    `json:"note,omitempty"`
	Data      []Data    `json:"data,omitempty"`   // its data folders (filled in by the backup)
	Status    string    `json:"status,omitempty"` // saved, partly, not saved, outside, no data (filled in by the backup)
}

// Data is a folder (or file) where a program keeps its data.
type Data struct {
	Path    string `json:"path"`              // relative to the home folder, or absolute when outside it
	Files   int    `json:"files"`             // files that matter (caches not counted)
	Bytes   int64  `json:"bytes"`             //
	Saved   int    `json:"saved"`             // of those, in the backup or already on another drive
	Outside bool   `json:"outside,omitempty"` // outside the home folder: copy by hand
	Known   string `json:"known,omitempty"`   // name of the knowledge-base entry it came from
	Advice  string `json:"advice,omitempty"`
}

// List returns the programs installed on this computer, sorted by name.
func List() []App {
	var out []App
	switch runtime.GOOS {
	case "windows":
		out = append(out, windowsApps()...)
		out = append(out, storeApps()...)
	case "darwin":
		out = append(out, macApps()...)
		out = append(out, brewApps()...)
	default:
		out = append(out, linuxPackages()...)
		out = append(out, snapApps()...)
		out = append(out, flatpakApps()...)
		out = append(out, appImages()...)
		out = append(out, brewApps()...) // Homebrew on Linux
		out = append(out, nixApps()...)
		out = append(out, distroboxes()...)
		out = append(out, virtualMachines()...)
	}
	out = append(out, devTools()...)
	out = append(out, containerApps()...)
	out = append(out, clusters()...)
	return Sort(out)
}

// Sort orders apps by name and removes exact duplicates.
func Sort(as []App) []App {
	sort.SliceStable(as, func(i, j int) bool {
		a, b := strings.ToLower(as[i].Name), strings.ToLower(as[j].Name)
		if a != b {
			return a < b
		}
		return as[i].Source < as[j].Source
	})
	out := as[:0]
	for i, a := range as {
		if i > 0 && a.Name == as[i-1].Name && a.Source == as[i-1].Source && a.Version == as[i-1].Version {
			continue
		}
		out = append(out, a)
	}
	return out
}

// run executes a command with a time limit and returns its output.
func run(name string, args ...string) ([]byte, bool) {
	if _, err := exec.LookPath(name); err != nil {
		found := false
		for _, dir := range extraBin() {
			if p := filepath.Join(dir, name); isExec(p) {
				name, found = p, true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out, err := hidecmd.CommandContext(ctx, name, args...).Output()
	if err != nil && len(out) == 0 {
		return nil, false
	}
	return out, true
}

// fileTime is when a file or folder was created (or, where unknown, last changed).
func fileTime(p string) (time.Time, string) {
	fi, err := os.Lstat(p)
	if err != nil {
		return time.Time{}, ""
	}
	if t, ok := btime.Get(p, fi); ok {
		return t, "installed"
	}
	return fi.ModTime(), "updated"
}

// dirSize adds up the sizes of the files under a folder (bounded, so a
// huge folder can't hold up the list).
func dirSize(root string) int64 {
	var total int64
	n := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if n++; n > 200000 {
			return filepath.SkipAll
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	return total
}

// ---------- Linux: dpkg / rpm / pacman ----------

func linuxPackages() []App {
	if out, ok := run("dpkg-query", "-W", "-f", "${Package}\t${Version}\t${Installed-Size}\t${Maintainer}\t${db:Status-Abbrev}\t${Priority}\t${Section}\n"); ok {
		manual := map[string]bool{}
		if m, ok := run("apt-mark", "showmanual"); ok {
			for _, l := range strings.Fields(string(m)) {
				manual[l] = true
			}
		}
		return ParseDpkg(out, manual, initialPackages("/var/log/installer/initial-status.gz"), dpkgInstallDates("/var/log"), "/var/lib/dpkg/info")
	}
	if out, ok := run("rpm", "-qa", "--qf", "%{NAME}\t%{VERSION}-%{RELEASE}\t%{SIZE}\t%{INSTALLTIME}\t%{VENDOR}\n"); ok {
		user := map[string]bool{}
		if u, ok := run("dnf", "repoquery", "--userinstalled", "--qf", "%{name}\n"); ok {
			for _, l := range strings.Fields(string(u)) {
				user[l] = true
			}
		}
		return ParseRPM(out, user)
	}
	if out, ok := run("pacman", "-Qi"); ok {
		return ParsePacman(out)
	}
	return nil
}

// ParseDpkg turns dpkg-query output into apps. Only packages the person
// chose (apt-mark showmanual), minus those the installer put on the system,
// are kept when that information is there.
func ParseDpkg(out []byte, manual, initial map[string]bool, dates map[string]time.Time, infoDir string) []App {
	var apps []App
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) < 5 || !strings.HasPrefix(f[4], "ii") {
			continue
		}
		name := f[0]
		// Pulled in by other programs, put there by the installer, or a part of
		// the system itself (libraries, kernels, fonts, translations).
		system := len(manual) > 0 && !manual[name] || initial[name]
		if len(f) >= 7 {
			prio, sec := strings.TrimSpace(f[5]), strings.TrimSpace(f[6])
			if prio == "required" || prio == "important" || strings.HasSuffix(sec, "libs") || strings.HasSuffix(sec, "libdevel") ||
				sec == "kernel" || strings.HasSuffix(sec, "/kernel") || strings.HasSuffix(sec, "fonts") || strings.HasSuffix(sec, "localization") {
				system = true
			}
		}
		if strings.HasPrefix(name, "lib") && !strings.HasPrefix(name, "libreoffice") || strings.HasPrefix(name, "gir1.2-") ||
			strings.HasSuffix(name, "-common") || strings.HasSuffix(name, "-data") || strings.HasPrefix(name, "linux-") {
			system = true
		}
		a := App{Name: name, ID: name, Version: f[1], Source: "apt", Publisher: maintainer(f[3]), System: system}
		if !system {
			a.Reinstall = "sudo apt install " + name
		}
		if kb, err := strconv.ParseInt(strings.TrimSpace(f[2]), 10, 64); err == nil {
			a.Size = kb * 1024
		}
		if t, ok := dates[name]; ok {
			a.Installed, a.DateKind = t, "installed"
		} else if infoDir != "" {
			for _, cand := range []string{name + ".list", name + ":amd64.list", name + ":arm64.list", name + ":i386.list", name + ":all.list"} {
				if fi, err := os.Stat(filepath.Join(infoDir, cand)); err == nil {
					a.Installed, a.DateKind = fi.ModTime(), "updated"
					break
				}
			}
		}
		apps = append(apps, a)
	}
	return apps
}

func maintainer(s string) string {
	if i := strings.Index(s, "<"); i > 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// initialPackages reads the list of packages the system installer put on
// the computer (Debian/Ubuntu keep it in /var/log/installer).
func initialPackages(p string) map[string]bool {
	m := map[string]bool{}
	f, err := os.Open(p)
	if err != nil {
		return m
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return m
	}
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if name, ok := strings.CutPrefix(sc.Text(), "Package: "); ok {
			m[strings.TrimSpace(name)] = true
		}
	}
	return m
}

var dpkgLogLine = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}) install ([^ :]+)`)

// dpkgInstallDates finds the first time each package was installed in
// /var/log/dpkg.log and its rotated copies.
func dpkgInstallDates(dir string) map[string]time.Time {
	dates := map[string]time.Time{}
	files, _ := filepath.Glob(filepath.Join(dir, "dpkg.log*"))
	for _, p := range files {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		var r io.Reader = f
		if strings.HasSuffix(p, ".gz") {
			if gz, err := gzip.NewReader(f); err == nil {
				r = gz
			}
		}
		ParseDpkgLog(r, dates)
		f.Close()
	}
	return dates
}

// ParseDpkgLog adds the earliest "install" time of each package to dates.
func ParseDpkgLog(r io.Reader, dates map[string]time.Time) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		m := dpkgLogLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], time.Local)
		if err != nil {
			continue
		}
		if old, ok := dates[m[2]]; !ok || t.Before(old) {
			dates[m[2]] = t
		}
	}
}

// ParseRPM turns rpm -qa output into apps (only user-installed ones when known).
func ParseRPM(out []byte, user map[string]bool) []App {
	var apps []App
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 5 || f[0] == "" || strings.HasPrefix(f[0], "gpg-pubkey") {
			continue
		}
		a := App{Name: f[0], ID: f[0], Version: f[1], Source: "rpm", Publisher: strings.TrimSpace(f[4]), DateKind: "installed",
			System: len(user) > 0 && !user[f[0]]}
		if !a.System {
			a.Reinstall = "sudo dnf install " + f[0]
		}
		if a.Publisher == "(none)" {
			a.Publisher = ""
		}
		a.Size, _ = strconv.ParseInt(f[2], 10, 64)
		if sec, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			a.Installed = time.Unix(sec, 0)
		}
		apps = append(apps, a)
	}
	return apps
}

// ParsePacman turns pacman -Qei (explicitly installed packages) into apps.
func ParsePacman(out []byte) []App {
	var apps []App
	var a App
	flush := func() {
		if a.Name != "" {
			a.Source = "pacman"
			if !a.System {
				a.Reinstall = "sudo pacman -S " + a.Name
			}
			apps = append(apps, a)
		}
		a = App{}
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(l) == "" {
			flush()
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "Name":
			a.Name, a.ID = v, v
		case "Version":
			a.Version = v
		case "Packager":
			a.Publisher = maintainer(v)
		case "Installed Size":
			a.Size = parseHumanSize(v)
		case "Install Reason":
			a.System = strings.Contains(v, "dependency")
		case "Install Date":
			for _, layout := range []string{"Mon 02 Jan 2006 15:04:05 MST", "Mon 2 Jan 2006 15:04:05 MST", "Mon Jan 2 15:04:05 2006", time.RFC1123} {
				if t, err := time.Parse(layout, v); err == nil {
					a.Installed, a.DateKind = t, "installed"
					break
				}
			}
		}
	}
	flush()
	return apps
}

// parseHumanSize reads sizes like "12.5 MiB", "1.2 GB", "340 kB", "512 B".
func parseHumanSize(s string) int64 {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", "."))
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	v, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0
	}
	unit := strings.ToLower(strings.TrimSpace(s[i:]))
	mult := 1.0
	switch {
	case strings.HasPrefix(unit, "k"):
		mult = 1 << 10
	case strings.HasPrefix(unit, "m"):
		mult = 1 << 20
	case strings.HasPrefix(unit, "g"):
		mult = 1 << 30
	case strings.HasPrefix(unit, "t"):
		mult = 1 << 40
	}
	return int64(v * mult)
}

// ---------- Linux: snap, Flatpak, AppImage ----------

func snapApps() []App {
	out, ok := run("snap", "list")
	if !ok {
		return nil
	}
	return ParseSnapList(out, "/var/lib/snapd/snaps")
}

// ParseSnapList turns `snap list` into apps, leaving out bases, the snapd
// runtime and theme/runtime snaps that come with other apps.
func ParseSnapList(out []byte, snapsDir string) []App {
	var apps []App
	lines := strings.Split(string(out), "\n")
	for i, l := range lines {
		f := strings.Fields(l)
		if i == 0 || len(f) < 4 {
			continue
		}
		name, ver, rev := f[0], f[1], f[2]
		notes := f[len(f)-1]
		system := strings.Contains(notes, "base") || strings.Contains(notes, "snapd") || name == "snapd" ||
			strings.HasPrefix(name, "core") || strings.HasPrefix(name, "gnome-") || strings.HasPrefix(name, "kf5-") || strings.HasPrefix(name, "kf6-") ||
			strings.HasPrefix(name, "gtk-") || strings.HasPrefix(name, "mesa-") || name == "bare" || strings.HasSuffix(name, "-themes") ||
			name == "snap-store" || name == "firmware-updater" || name == "desktop-security-center" || name == "prompting-client" || name == "snapd-desktop-integration"
		a := App{Name: name, ID: name, Version: ver, Source: "snap", Location: "/snap/" + name, System: system}
		if !system {
			a.Reinstall = "sudo snap install " + name
			if len(f) >= 4 && f[3] != "-" && f[3] != "latest/stable" {
				a.Reinstall += " --channel=" + f[3]
			}
			if strings.Contains(notes, "classic") {
				a.Reinstall += " --classic"
			}
		}
		if len(f) >= 5 {
			a.Publisher = strings.TrimSuffix(f[4], "✓")
			a.Publisher = strings.TrimSuffix(a.Publisher, "**")
		}
		if fi, err := os.Stat(filepath.Join(snapsDir, name+"_"+rev+".snap")); err == nil {
			a.Size = fi.Size()
			a.Installed, a.DateKind = fi.ModTime(), "updated"
		}
		apps = append(apps, a)
	}
	return apps
}

func flatpakApps() []App {
	home, _ := os.UserHomeDir()
	dir := func(kind string) func(id, inst string) string {
		return func(id, inst string) string {
			if inst == "user" {
				return filepath.Join(home, ".local/share/flatpak", kind, id)
			}
			return filepath.Join("/var/lib/flatpak", kind, id)
		}
	}
	var apps []App
	if out, ok := run("flatpak", "list", "--app", "--columns=application,name,version,size,installation,origin"); ok {
		apps = append(apps, ParseFlatpakList(out, dir("app"))...)
	}
	if out, ok := run("flatpak", "list", "--runtime", "--columns=application,name,version,size,installation,origin"); ok {
		for _, a := range ParseFlatpakList(out, dir("runtime")) {
			a.System, a.Kind, a.Reinstall = true, "runtime", ""
			apps = append(apps, a)
		}
	}
	return apps
}

// ParseFlatpakList turns `flatpak list --app --columns=application,name,
// version,size,installation,origin` into apps.
func ParseFlatpakList(out []byte, appDir func(id, installation string) string) []App {
	var apps []App
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 4 || f[0] == "" || f[0] == "Application ID" {
			continue
		}
		a := App{ID: f[0], Name: f[1], Version: f[2], Size: parseHumanSize(f[3]), Source: "flatpak"}
		if a.Name == "" {
			a.Name = f[0]
		}
		inst := ""
		if len(f) > 4 {
			inst = f[4]
		}
		origin := ""
		if len(f) > 5 {
			origin = strings.TrimSpace(f[5])
		}
		a.Note = "Flatpak from " + origin + " – what GNOME Software, Bazaar, KDE Discover and Warehouse install; settings in ~/.var/app/" + a.ID
		a.Reinstall = "flatpak install -y "
		if inst == "user" {
			a.Reinstall += "--user "
		}
		if origin != "" {
			a.Reinstall += origin + " "
		}
		a.Reinstall += a.ID
		if appDir != nil {
			dir := appDir(f[0], inst)
			a.Location = dir
			a.Installed, a.DateKind = fileTime(dir)
		}
		apps = append(apps, a)
	}
	return apps
}

func appImages() []App {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var apps []App
	for _, dir := range []string{"Applications", "AppImages", ".local/bin", "Downloads", "Desktop", "bin"} {
		ents, _ := os.ReadDir(filepath.Join(home, dir))
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".appimage") {
				continue
			}
			p := filepath.Join(home, dir, e.Name())
			a := App{Name: strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), Source: "appimage", Location: p,
				Note: "an AppImage is one file: the backup keeps it if it is in your home folder"}
			if fi, err := e.Info(); err == nil {
				a.Size = fi.Size()
			}
			a.Installed, a.DateKind = fileTime(p)
			apps = append(apps, a)
		}
	}
	return apps
}

// ---------- macOS ----------

func macApps() []App {
	home, _ := os.UserHomeDir()
	var apps []App
	for _, dir := range []string{"/Applications", "/Applications/Utilities", filepath.Join(home, "Applications")} {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			a := App{Name: strings.TrimSuffix(e.Name(), ".app"), Source: "mac app", Location: p}
			if out, ok := run("mdls", "-name", "kMDItemCFBundleIdentifier", "-name", "kMDItemVersion",
				"-name", "kMDItemDateAdded", "-name", "kMDItemPhysicalSize", p); ok {
				ApplyMdls(&a, out)
			}
			if a.Installed.IsZero() {
				a.Installed, a.DateKind = fileTime(p)
			}
			if a.Size == 0 {
				a.Size = dirSize(p)
			}
			apps = append(apps, a)
		}
	}
	return apps
}

// ApplyMdls fills in an app from `mdls` output.
func ApplyMdls(a *App, out []byte) {
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"`)
		if v == "(null)" || v == "" {
			continue
		}
		switch k {
		case "kMDItemCFBundleIdentifier":
			a.ID = v
		case "kMDItemVersion":
			a.Version = v
		case "kMDItemDateAdded":
			if t, err := time.Parse("2006-01-02 15:04:05 -0700", v); err == nil {
				a.Installed, a.DateKind = t, "installed"
			}
		case "kMDItemPhysicalSize":
			a.Size, _ = strconv.ParseInt(v, 10, 64)
		}
	}
}

func brewApps() []App {
	out, ok := run("brew", "info", "--json=v2", "--installed")
	if !ok {
		return nil
	}
	cellar := ""
	if c, ok := run("brew", "--cellar"); ok {
		cellar = strings.TrimSpace(string(c))
	}
	return ParseBrew(out, cellar)
}

// ParseBrew turns `brew info --json=v2 --installed` into apps: formulae the
// person asked for (not dependencies) and casks.
func ParseBrew(out []byte, cellar string) []App {
	var r struct {
		Formulae []struct {
			Name      string `json:"name"`
			Desc      string `json:"desc"`
			Installed []struct {
				Version   string `json:"version"`
				Time      int64  `json:"time"`
				OnRequest bool   `json:"installed_on_request"`
			} `json:"installed"`
		} `json:"formulae"`
		Casks []struct {
			Token         string   `json:"token"`
			Name          []string `json:"name"`
			Installed     string   `json:"installed"`
			InstalledTime int64    `json:"installed_time"`
		} `json:"casks"`
	}
	if json.Unmarshal(out, &r) != nil {
		return nil
	}
	var apps []App
	for _, f := range r.Formulae {
		if len(f.Installed) == 0 || !f.Installed[0].OnRequest {
			continue
		}
		a := App{Name: f.Name, ID: f.Name, Version: f.Installed[0].Version, Source: "homebrew", Reinstall: "brew install " + f.Name}
		if f.Installed[0].Time > 0 {
			a.Installed, a.DateKind = time.Unix(f.Installed[0].Time, 0), "installed"
		}
		if cellar != "" {
			a.Location = filepath.Join(cellar, f.Name)
			a.Size = dirSize(a.Location)
		}
		apps = append(apps, a)
	}
	for _, c := range r.Casks {
		name := c.Token
		if len(c.Name) > 0 {
			name = c.Name[0]
		}
		a := App{Name: name, ID: c.Token, Version: c.Installed, Source: "homebrew cask", Reinstall: "brew install --cask " + c.Token}
		if c.InstalledTime > 0 {
			a.Installed, a.DateKind = time.Unix(c.InstalledTime, 0), "installed"
		}
		apps = append(apps, a)
	}
	return apps
}

// ---------- Windows ----------

var uninstallKeys = []string{
	`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`,
	`HKCU\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`,
}

func windowsApps() []App {
	var apps []App
	for _, k := range uninstallKeys {
		if out, ok := run("reg", "query", k, "/s"); ok {
			apps = append(apps, ParseRegUninstall(out)...)
		}
	}
	return apps
}

var regValue = regexp.MustCompile(`^\s{4}(\S.*?)\s{4}(REG_[A-Z_]+)(?:\s{4}(.*))?$`)

// ParseRegUninstall turns `reg query …\Uninstall /s` into apps, leaving out
// system components, updates and entries without a name.
func ParseRegUninstall(out []byte) []App {
	var apps []App
	vals := map[string]string{}
	flush := func() {
		name := vals["DisplayName"]
		if name != "" && vals["SystemComponent"] != "0x1" && vals["ParentKeyName"] == "" &&
			vals["ReleaseType"] != "Update" && vals["ReleaseType"] != "Hotfix" && !strings.HasPrefix(name, "KB") {
			a := App{Name: name, Version: vals["DisplayVersion"], Publisher: vals["Publisher"], Source: "windows",
				Location: strings.Trim(vals["InstallLocation"], `"`)}
			if d := vals["InstallDate"]; len(d) == 8 {
				if t, err := time.ParseInLocation("20060102", d, time.Local); err == nil {
					a.Installed, a.DateKind = t, "installed"
				}
			}
			if s := vals["EstimatedSize"]; strings.HasPrefix(s, "0x") {
				if kb, err := strconv.ParseInt(s[2:], 16, 64); err == nil {
					a.Size = kb * 1024
				}
			}
			if a.Installed.IsZero() && a.Location != "" {
				a.Installed, a.DateKind = fileTime(a.Location)
			}
			apps = append(apps, a)
		}
		vals = map[string]string{}
	}
	for _, l := range strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n") {
		if strings.HasPrefix(l, "HKEY_") {
			flush()
			continue
		}
		if m := regValue.FindStringSubmatch(l); m != nil {
			vals[m[1]] = strings.TrimSpace(m[3])
		}
	}
	flush()
	return apps
}

func storeApps() []App {
	out, ok := run("powershell", "-NoProfile", "-Command",
		"Get-AppxPackage | Where-Object { -not $_.IsFramework -and $_.SignatureKind -eq 'Store' } | "+
			"Select-Object Name, Version, Publisher, InstallLocation, PackageFamilyName | ConvertTo-Json -Compress")
	if !ok {
		return nil
	}
	return ParseAppx(out)
}

// ParseAppx turns Get-AppxPackage JSON into apps.
func ParseAppx(out []byte) []App {
	type pkg struct {
		Name, Version, Publisher, InstallLocation, PackageFamilyName string
	}
	var list []pkg
	if json.Unmarshal(out, &list) != nil {
		var one pkg
		if json.Unmarshal(out, &one) != nil || one.Name == "" {
			return nil
		}
		list = []pkg{one}
	}
	var apps []App
	for _, p := range list {
		if strings.HasPrefix(p.Name, "Microsoft.") && (strings.Contains(p.Name, "Extension") || strings.Contains(p.Name, "VCLibs")) {
			continue
		}
		a := App{Name: p.Name, ID: p.PackageFamilyName, Version: p.Version, Source: "store", Location: p.InstallLocation}
		if pub, _, ok := strings.Cut(strings.TrimPrefix(p.Publisher, "CN="), ","); ok || pub != "" {
			a.Publisher = pub
		}
		if a.Location != "" {
			a.Installed, a.DateKind = fileTime(a.Location)
		}
		apps = append(apps, a)
	}
	return apps
}
