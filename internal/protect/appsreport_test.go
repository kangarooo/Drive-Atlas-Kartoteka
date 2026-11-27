package protect

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func TestWithAppsWindows(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "h", Label: "PC", Folder: "C:/Users/anna"})
	_ = st.PutDrive(catalog.Drive{ID: "x", Label: "Backup"})
	_ = st.SaveEntries("h", []catalog.Entry{
		{Path: "Documents/Adobe/Premiere Pro/24.0/Profile-anna/Win/Keyboard Shortcuts/mine.kys", Size: 100},
		{Path: "AppData/Roaming/Adobe/Premiere Pro/24.0/prefs.txt", Size: 40},
		{Path: "AppData/Roaming/obs-studio/basic/scenes/Untitled.json", Size: 30},
		{Path: "AppData/Roaming/Telegram Desktop/tdata/key_datas", Size: 60},
		{Path: "AppData/Roaming/Audacity/audacity.cfg", Size: 5},
		{Path: "Pictures/old.jpg", Size: 77},
	})
	_ = st.SaveEntries("x", []catalog.Entry{{Path: "Old/audacity.cfg", Size: 5}})
	d, _ := st.Drive("h")
	u, err := Select(st, d, SelectOptions{GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	list := []apps.App{
		{Name: "Adobe Premiere Pro 2024", Version: "24.0", Source: "windows"},
		{Name: "OBS Studio", Source: "windows"},
		{Name: "Telegram Desktop", Source: "windows"},
		{Name: "Audacity 3.4.2", Source: "windows"},
		{Name: "7-Zip 23.01 (x64)", Source: "windows"},
	}
	u = WithApps(st, u, list, "windows")
	by := map[string]apps.App{}
	for _, a := range u.Apps {
		by[a.Name] = a
	}
	pp := by["Adobe Premiere Pro 2024"]
	var paths []string
	for _, d := range pp.Data {
		paths = append(paths, d.Path)
	}
	joined := strings.Join(paths, " | ")
	if !strings.Contains(joined, "Documents/Adobe/Premiere Pro") || !strings.Contains(joined, "AppData/Roaming/Adobe/Premiere Pro") {
		t.Errorf("Premiere must have its Documents and AppData folders: %s", joined)
	}
	if pp.Status != "saved" || by["OBS Studio"].Status != "saved" || by["Telegram Desktop"].Status != "saved" {
		t.Errorf("statuses: %s %s %s", pp.Status, by["OBS Studio"].Status, by["Telegram Desktop"].Status)
	}
	// Audacity's settings are already on the backup drive: safe, so ✓.
	if by["Audacity 3.4.2"].Status != "saved" {
		t.Errorf("audacity %+v", by["Audacity 3.4.2"])
	}
	if by["7-Zip 23.01 (x64)"].Status != "no data" {
		t.Errorf("7-zip %+v", by["7-Zip 23.01 (x64)"])
	}
	txt := AppsText(u.Apps, false)
	if !strings.Contains(txt, "✓    ✓    –   Adobe Premiere Pro 2024") || !strings.Contains(AppsCSV(u.Apps), "Documents/Adobe/Premiere Pro") {
		t.Error(txt)
	}
	// Choices: main folders vs. only what no other drive has.
	var main, uniq int64
	for _, c := range u.Choices {
		switch c.ID {
		case "main":
			main = c.Bytes
		case "unique":
			uniq = c.Bytes
		}
	}
	if main != 312 || uniq != 312-5 {
		t.Errorf("choices %+v", u.Choices)
	}
	if !strings.Contains(ChoicesText(u.Choices), "less than main folders") {
		t.Error(ChoicesText(u.Choices))
	}
}

func TestWithAppsNotSaved(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "h", Label: "PC", Folder: "/home/anna"})
	_ = st.SaveEntries("h", []catalog.Entry{{Path: ".config/darktable/darktablerc", Size: 10}, {Path: ".config/darktable/library.db", Size: 20}})
	d, _ := st.Drive("h")
	u, _ := Select(st, d, SelectOptions{GOOS: "linux"})
	u.Paths = u.Paths[:1] // pretend only one file goes into the backup
	u.Covered = nil
	u = WithApps(st, u, []apps.App{{Name: "darktable", ID: "darktable", Source: "apt"}}, "linux")
	if u.Apps[0].Status != "partly" {
		t.Errorf("%+v", u.Apps[0])
	}
}

func TestBackupKeepsSystemSettingsAndScripts(t *testing.T) {
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".docker"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".docker/config.json"), []byte("{}"), 0o644)
	etc := filepath.Join(t.TempDir(), "fstab")
	_ = os.WriteFile(etc, []byte("UUID=x / ext4 defaults 0 1\n"), 0o644)
	u := Unique{Folder: home, Paths: []string{".docker/config.json"}, Files: 1,
		System: []SysFile{{Path: etc, Why: "drives", Readable: true}, {Path: "/etc/NetworkManager/system-connections/home.nmconnection", Why: "Wi-Fi"}},
		Apps: []apps.App{{Name: "gimp", Source: "apt", Reinstall: "sudo apt install gimp", Status: "no data"},
			{Name: "db_data", Source: "docker", Kind: "volume", Reinstall: "docker run … db_data.tar.gz", Status: "copy by hand"}}}
	dir := t.TempDir()
	if _, err := BackupArchive(u, dir, FormatTar, "", nil); err != nil {
		t.Fatal(err)
	}
	ms, _ := filepath.Glob(filepath.Join(dir, "*.tar"))
	if len(ms) != 1 {
		t.Fatalf("no tar in %s", dir)
	}
	f, _ := os.Open(ms[0])
	defer f.Close()
	names := map[string]bool{}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names[h.Name] = true
	}
	for _, want := range []string{"system-config" + etc, "reinstall-apps.sh", "save-before-reinstall.sh", "copy-system-settings-with-sudo.sh", "INSTALLED-APPS.txt", "home/.docker/config.json"} {
		if !names[want] {
			t.Errorf("missing %s in %v", want, names)
		}
	}
}
