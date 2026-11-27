package protect

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/vault"
)

func write(t *testing.T, p, body string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOffloadToTwoDrives(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	card := t.TempDir()
	write(t, filepath.Join(card, "DCIM/100CANON/IMG_1.CR2"), "raw one")
	write(t, filepath.Join(card, "DCIM/100CANON/IMG_1.JPG"), "jpg one")
	write(t, filepath.Join(card, "DCIM/100CANON/IMG_1.THM"), "thumb")
	write(t, filepath.Join(card, "MISC/AUTPRINT.MRK"), "x")
	a, b := t.TempDir(), t.TempDir()
	_ = st.PutDrive(catalog.Drive{ID: "A", Label: "Work"})
	_ = st.PutDrive(catalog.Drive{ID: "B", Label: "Backup"})
	ts := []Target{{DriveID: "A", Root: a, Folder: "Imports"}, {DriveID: "B", Root: b, Folder: "Imports"}}
	rep, err := Offload(st, card, ts, OffloadOptions{Pattern: "{date:YYYY-MM-DD}"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Copied != 2 || rep.Failed != 0 || !rep.SafeEverywhere() {
		t.Fatalf("%+v", rep)
	}
	day := time.Now().Format("2006-01-02")
	for _, root := range []string{a, b} {
		got, err := os.ReadFile(filepath.Join(root, "Imports", day, "IMG_1.CR2"))
		if err != nil || string(got) != "raw one" {
			t.Fatalf("copy missing in %s: %v", root, err)
		}
		if _, err := os.Stat(filepath.Join(root, "Imports", day, "IMG_1.THM")); err == nil {
			t.Fatal("camera thumbnails should stay on the card")
		}
	}
	if es, _ := st.Entries("B"); len(es) < 3 {
		t.Fatalf("catalog of the target not updated: %+v", es)
	}
	if _, err := os.Stat(filepath.Join(card, "DCIM/100CANON/IMG_1.CR2")); err != nil {
		t.Fatal("the card must not be changed")
	}
	// Running it again finds everything already there.
	rep2, _ := Offload(st, card, ts, OffloadOptions{Pattern: "{date:YYYY-MM-DD}"})
	if rep2.Present != 2 || rep2.Copied != 0 {
		t.Fatalf("second run: %+v", rep2)
	}
	// A different file with the same name is never overwritten.
	write(t, filepath.Join(card, "DCIM/100CANON/IMG_1.JPG"), "changed!")
	rep3, _ := Offload(st, card, ts, OffloadOptions{Pattern: "{date:YYYY-MM-DD}"})
	if rep3.Failed != 1 {
		t.Fatalf("clash not reported: %+v", rep3)
	}
	if got, _ := os.ReadFile(filepath.Join(a, "Imports", day, "IMG_1.JPG")); string(got) != "jpg one" {
		t.Fatal("a file was overwritten")
	}
	if len(Reports(st)) == 0 {
		t.Fatal("offload not recorded")
	}
	if _, err := Offload(st, card, []Target{ts[0], {DriveID: "A", Root: a, Folder: "Other"}}, OffloadOptions{}); err == nil {
		t.Fatal("two targets on one drive must be refused")
	}
}

func TestBackupStatus(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "w", Label: "Work"})
	_ = st.PutDrive(catalog.Drive{ID: "b", Label: "Backup", Role: "backup"})
	var w, b []catalog.Entry
	for i := 0; i < 6; i++ {
		n := string(rune('a' + i))
		w = append(w, catalog.Entry{Path: "Smith/" + n + ".CR2", Size: int64(1000 + i)})
		b = append(b, catalog.Entry{Path: "2024/Smith/" + n + ".CR2", Size: int64(1000 + i)})
		w = append(w, catalog.Entry{Path: "Jones/" + n + ".NEF", Size: int64(2000 + i)})
		w = append(w, catalog.Entry{Path: "Lee/" + n + ".JPG", Size: int64(3000 + i)})
		if i < 3 {
			b = append(b, catalog.Entry{Path: "Lee/" + n + ".JPG", Size: int64(3000 + i)})
		}
	}
	_ = st.SaveEntries("w", w)
	_ = st.SaveEntries("b", b)
	ss, err := BackupStatus(st, StatusOptions{DriveID: "w"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range ss {
		got[s.Folder] = s.OnlyOn
	}
	if got["Jones"] != "only here" || got["Lee"] != "partly" || got["Smith"] != "" {
		t.Fatalf("status = %v", got)
	}
	all, _ := BackupStatus(st, StatusOptions{DriveID: "w", All: true})
	for _, s := range all {
		if s.Folder == "Smith" && (!s.Backup || s.OnlyOn != "backed up") {
			t.Fatalf("Smith: %+v", s)
		}
	}
}

func TestHealth(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	now := time.Now()
	_ = st.PutDrive(catalog.Drive{ID: "f", Label: "Full", Capacity: 1000, FreeBytes: 20, LastSeen: now, LastScan: now})
	_ = st.PutDrive(catalog.Drive{ID: "o", Label: "Old", Capacity: 1000, FreeBytes: 500, LastSeen: now.AddDate(-3, 0, 0), LastScan: now.AddDate(-3, 0, 0)})
	_ = st.PutDrive(catalog.Drive{ID: "g", Label: "Good", Capacity: 1000, FreeBytes: 500, LastSeen: now, LastScan: now})
	ws := Health(st, HealthOptions{Online: map[string]string{"f": "", "g": ""}, Now: now, NoSMART: true})
	byDrive := map[string][]string{}
	for _, w := range ws {
		byDrive[w.Label] = append(byDrive[w.Label], w.Level+": "+w.Text)
	}
	if len(byDrive["Full"]) == 0 || !strings.HasPrefix(byDrive["Full"][0], "bad") {
		t.Errorf("full drive: %v", byDrive)
	}
	if len(byDrive["Old"]) == 0 || !strings.Contains(strings.Join(byDrive["Old"], " "), "not connected for 3") {
		t.Errorf("old drive: %v", byDrive)
	}
	if len(byDrive["Good"]) != 0 {
		t.Errorf("good drive warned: %v", byDrive["Good"])
	}
}

func TestReinstallBackupAndRestore(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	home := t.TempDir()
	write(t, filepath.Join(home, "Documents/thesis.docx"), "only here")
	write(t, filepath.Join(home, "Documents/copied.pdf"), "also elsewhere")
	write(t, filepath.Join(home, ".cache/big.bin"), "rebuildable")
	write(t, filepath.Join(home, ".ssh/id_ed25519"), "key")
	write(t, filepath.Join(home, "Secrets/passwords.kdbx"), "vault")
	_ = st.PutDrive(catalog.Drive{ID: "h", Label: "Laptop", Folder: home})
	_ = st.PutDrive(catalog.Drive{ID: "x", Label: "Backup"})
	_ = st.SaveEntries("h", []catalog.Entry{{Path: "Documents/thesis.docx", Size: 9}, {Path: "Documents/copied.pdf", Size: 14},
		{Path: ".cache/big.bin", Size: 11}, {Path: ".ssh/id_ed25519", Size: 3}, {Path: "Secrets/passwords.kdbx", Size: 5}})
	_ = st.SaveEntries("x", []catalog.Entry{{Path: "Old/copied.pdf", Size: 14}})
	d, _ := st.Drive("h")
	u, err := OnlyHere(st, d)
	if err != nil {
		t.Fatal(err)
	}
	if u.Files != 3 || u.Skipped != 11 || len(u.KeyFiles) != 1 {
		t.Fatalf("%+v", u)
	}
	ssh := false
	for _, l := range u.Locations {
		ssh = ssh || l.Name == "SSH keys"
	}
	if !ssh {
		t.Fatal("SSH keys not noticed")
	}
	dst := t.TempDir()
	res, err := BackupUnique(st, u, Target{DriveID: "x", Root: dst, Folder: "Reinstall"}, nil)
	if err != nil || res.Copied != 3 || res.Failed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	for _, f := range []string{"manifest.json", "CHECKLIST.txt", "INSTALLED-PROGRAMS.txt", "home/Documents/thesis.docx"} {
		if _, err := os.Stat(filepath.Join(res.Folder, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	// New, empty home: restore everything; a file that is there and
	// different is kept.
	newHome := t.TempDir()
	write(t, filepath.Join(newHome, "Documents/thesis.docx"), "newer version")
	rr, err := Restore(res.Folder, newHome, nil)
	if err != nil || rr.Restored != 2 || rr.Kept != 1 {
		t.Fatalf("%+v %v", rr, err)
	}
	if got, _ := os.ReadFile(filepath.Join(newHome, "Documents/thesis.docx")); string(got) != "newer version" {
		t.Fatal("restore overwrote a file")
	}
	if got, _ := os.ReadFile(filepath.Join(newHome, ".ssh/id_ed25519")); string(got) != "key" {
		t.Fatal("not restored")
	}
	// A damaged backup copy is detected.
	write(t, filepath.Join(res.Folder, "home/Secrets/passwords.kdbx"), "tampered")
	rr2, _ := Restore(res.Folder, t.TempDir(), nil)
	if rr2.Failed != 1 {
		t.Fatalf("damaged copy not detected: %+v", rr2)
	}
}

func TestEncryptedBackupAndRestore(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "Documents/thesis.docx"), "only here")
	write(t, filepath.Join(home, ".ssh/id_ed25519"), "secret key material")
	u := Unique{Folder: home, Paths: []string{"Documents/thesis.docx", ".ssh/id_ed25519"}, Files: 2}
	dir := t.TempDir()
	res, err := BackupEncrypted(u, dir, "a long password", nil)
	if err != nil || res.Files != 2 || res.Failed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	raw, _ := os.ReadFile(res.File)
	if strings.Contains(string(raw), "secret key material") || strings.Contains(string(raw), "thesis") {
		t.Fatal("the backup is not encrypted")
	}
	if _, err := os.Stat(filepath.Join(dir, "README – Drive Atlas backup.txt")); err != nil {
		t.Fatal("no README next to the backup")
	}
	if _, err := RestoreEncrypted(res.File, t.TempDir(), "wrong password", nil); err == nil {
		t.Fatal("a wrong password must fail")
	}
	newHome := t.TempDir()
	write(t, filepath.Join(newHome, "Documents/thesis.docx"), "newer")
	rr, err := RestoreEncrypted(res.File, newHome, "a long password", nil)
	if err != nil || rr.Restored != 1 || rr.Kept != 1 || rr.Failed != 0 {
		t.Fatalf("%+v %v", rr, err)
	}
	if b, _ := os.ReadFile(filepath.Join(newHome, ".ssh/id_ed25519")); string(b) != "secret key material" {
		t.Fatal("not restored")
	}
	if b, _ := os.ReadFile(filepath.Join(newHome, "Documents/thesis.docx")); string(b) != "newer" {
		t.Fatal("an existing file was overwritten")
	}
	if _, err := os.Stat(filepath.Join(newHome, "Drive Atlas restore – CHECKLIST.txt")); err != nil {
		t.Fatal("checklist not restored")
	}
	// A damaged file is refused and nothing half-restored is left behind.
	raw[len(raw)-40] ^= 0xff
	os.WriteFile(res.File, raw, 0o600)
	empty := t.TempDir()
	if _, err := RestoreEncrypted(res.File, empty, "a long password", nil); err == nil {
		t.Fatal("damage not noticed")
	}
	left, _ := filepath.Glob(filepath.Join(empty, "*", "*.drive-atlas-part"))
	if len(left) != 0 {
		t.Fatalf("partial files left: %v", left)
	}
}

func TestKnowledgeBaseWindows(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "h", Label: "PC", Folder: "C:/Users/anna"})
	_ = st.PutDrive(catalog.Drive{ID: "x", Label: "Backup"})
	_ = st.SaveEntries("h", []catalog.Entry{
		{Path: "Documents/Adobe/Premiere Pro/24.0/Profile-anna/Win/Keyboard Shortcuts/mine.kys", Size: 100},
		{Path: "AppData/Local/Packages/Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe/LocalState/plum.sqlite", Size: 200},
		{Path: "AppData/Local/Packages/SomeGame_123/LocalCache/big.bin", Size: 9000},
		{Path: "AppData/Local/Google/Chrome/User Data/Default/Bookmarks", Size: 50},
		{Path: "AppData/Local/Google/Chrome/User Data/Default/Cache/Cache_Data/f_0001", Size: 7000},
		{Path: "AppData/Roaming/obs-studio/basic/scenes/Untitled.json", Size: 30},
		{Path: "Documents/report.docx", Size: 10},
		{Path: "Pictures/old.jpg", Size: 77},
	})
	_ = st.SaveEntries("x", []catalog.Entry{{Path: "Old/old.jpg", Size: 77}})
	d, _ := st.Drive("h")
	u, err := Select(st, d, SelectOptions{GOOS: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, p := range u.Paths {
		have[p] = true
	}
	if !have["AppData/Local/Packages/Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe/LocalState/plum.sqlite"] {
		t.Error("Sticky Notes must be kept although AppData/Local/Packages is skipped")
	}
	if have["AppData/Local/Packages/SomeGame_123/LocalCache/big.bin"] || have["AppData/Local/Google/Chrome/User Data/Default/Cache/Cache_Data/f_0001"] {
		t.Error("caches must be left out")
	}
	if !have["AppData/Local/Google/Chrome/User Data/Default/Bookmarks"] || have["Pictures/old.jpg"] {
		t.Errorf("selection: %v", u.Paths)
	}
	names := map[string]bool{}
	for _, l := range u.Locations {
		names[l.Name] = true
	}
	for _, want := range []string{"Adobe Premiere Pro (per version)", "Sticky Notes", "Google Chrome profile", "OBS Studio scenes"} {
		if !names[want] {
			t.Errorf("missing location %q in %v", want, names)
		}
	}
	if len(u.AppData) != 3 || u.AppData[0].Path != "AppData/Roaming" || len(u.Education) == 0 {
		t.Fatalf("appdata %+v", u.AppData)
	}
	all, _ := Select(st, d, SelectOptions{GOOS: "windows", All: true})
	if all.Files != u.Files+1 {
		t.Fatalf("all files: %d vs %d", all.Files, u.Files)
	}
}

func TestDotFiles(t *testing.T) {
	ds := DotFiles([]string{".bashrc", ".config/fish/config.fish", ".config/Code/User/settings.json", ".cache/x", "Documents/a"}, []int64{1, 2, 3, 4, 5})
	if len(ds) != 2 || ds[0].Name != ".bashrc" || ds[1].Name != ".config" || ds[1].Files != 2 {
		t.Fatalf("%+v", ds)
	}
}

func TestAllFormats(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "Documents/a.txt"), strings.Repeat("alpha ", 1000))
	write(t, filepath.Join(home, "Pictures/2024/b.jpg"), "beta")
	write(t, filepath.Join(home, ".config/app/c.conf"), "gamma")
	u := Unique{Folder: home, Paths: []string{"Documents/a.txt", "Pictures/2024/b.jpg", ".config/app/c.conf"}}
	for _, f := range []string{FormatTar, FormatGzip, FormatBzip2, FormatZstd, FormatVault} {
		pw := ""
		if f == FormatVault {
			pw = "format password"
		}
		res, err := BackupArchive(u, t.TempDir(), f, pw, nil)
		if err != nil {
			if strings.Contains(err.Error(), "isn't installed") {
				t.Logf("%s skipped: %v", f, err)
				continue
			}
			t.Fatalf("%s: %v", f, err)
		}
		if !strings.HasSuffix(res.File, "."+FileExt(f)) || res.Files != 3 {
			t.Fatalf("%s: %+v", f, res)
		}
		info, err := Inspect(res.File, pw)
		if err != nil || len(info.Files) != 3 || info.Checklist == "" || info.OldHome != home {
			t.Fatalf("%s inspect: %+v %v", f, info, err)
		}
		// Only the Pictures folder, into a new place.
		dst := t.TempDir()
		rr, err := RestoreAny(res.File, "", RestoreOptions{Password: pw, Only: []string{"Pictures"}, To: dst})
		if err != nil || rr.Restored != 1 {
			t.Fatalf("%s restore: %+v %v", f, rr, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dst, "Pictures/2024/b.jpg")); string(b) != "beta" {
			t.Fatalf("%s: wrong content", f)
		}
		if _, err := os.Stat(filepath.Join(dst, "Documents/a.txt")); err == nil {
			t.Fatalf("%s: restored more than asked", f)
		}
	}
	if _, err := Inspect(func() string {
		r, _ := BackupArchive(u, t.TempDir(), FormatVault, "x password", nil)
		return r.File
	}(), ""); !errors.Is(err, ErrNeedPassword) {
		t.Fatalf("no password: %v", err)
	}
}

func TestEditedPlainFolder(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	home := t.TempDir()
	write(t, filepath.Join(home, "notes.txt"), "original")
	write(t, filepath.Join(home, "other.txt"), "other")
	_ = st.PutDrive(catalog.Drive{ID: "x", Label: "Backup"})
	u := Unique{Folder: home, Paths: []string{"notes.txt", "other.txt"}}
	res, err := BackupUnique(st, u, Target{DriveID: "x", Root: t.TempDir(), Folder: "B"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Someone opened the backup and fixed a typo in it.
	write(t, filepath.Join(res.Folder, "home/notes.txt"), "original, edited in the backup")
	info, _ := Inspect(res.Folder, "")
	edited := 0
	for _, f := range info.Files {
		if f.Edited {
			edited++
		}
	}
	if edited != 1 {
		t.Fatalf("edited not shown: %+v", info.Files)
	}
	dst := t.TempDir()
	rr, _ := RestoreAny(res.Folder, dst, RestoreOptions{})
	if rr.Restored != 1 || rr.Edited != 1 || rr.Failed != 1 {
		t.Fatalf("without accepting: %+v", rr)
	}
	rr, _ = RestoreAny(res.Folder, dst, RestoreOptions{AcceptEdited: true})
	if rr.Restored != 1 || rr.Present != 1 {
		t.Fatalf("accepting: %+v", rr)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "notes.txt")); string(b) != "original, edited in the backup" {
		t.Fatal("edited version not restored")
	}
}

// Backups made by version 1.1 hold an uncompressed tar inside the encryption.
func TestReadsVersion11Backups(t *testing.T) {
	var buf bytes.Buffer
	vw, _ := vault.NewWriter(&buf, "old password")
	tw := tar.NewWriter(vw)
	body := "kept since 1.1"
	tw.WriteHeader(&tar.Header{Name: "home/x.txt", Mode: 0o644, Size: int64(len(body))})
	tw.Write([]byte(body))
	sum := sha256.Sum256([]byte(body))
	man := `{"made":"2026-11-27T00:00:00Z","host":"old","home":"/home/old","files":{"x.txt":"` + hex.EncodeToString(sum[:]) + `"},"version":1}`
	tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o644, Size: int64(len(man))})
	tw.Write([]byte(man))
	tw.Close()
	vw.Close()
	p := filepath.Join(t.TempDir(), "old.drive-atlas-backup")
	os.WriteFile(p, buf.Bytes(), 0o600)
	dst := t.TempDir()
	rr, err := RestoreAny(p, dst, RestoreOptions{Password: "old password"})
	if err != nil || rr.Restored != 1 {
		t.Fatalf("%+v %v", rr, err)
	}
}

func TestImportFromOldDisk(t *testing.T) {
	vol := t.TempDir() // an old Linux system disk, as mounted
	write(t, filepath.Join(vol, "etc/hostname"), "old")
	write(t, filepath.Join(vol, "home/anna/Documents/thesis.txt"), "old thesis")
	write(t, filepath.Join(vol, "home/anna/.config/obs-studio/scenes.json"), "{}")
	write(t, filepath.Join(vol, "home/anna/.cache/big/blob"), strings.Repeat("x", 5000))
	write(t, filepath.Join(vol, "home/anna/Documents/notes.txt"), "old notes")
	homes := FindHomes(vol)
	if len(homes) != 1 || homes[0].User != "anna" || homes[0].OS != "linux" {
		t.Fatalf("%+v", homes)
	}
	win := t.TempDir()
	write(t, filepath.Join(win, "Windows/System32/x.dll"), "")
	write(t, filepath.Join(win, "Users/Public/x"), "")
	write(t, filepath.Join(win, "Users/Janis/Documents/a.docx"), "a")
	if h := FindHomes(win); len(h) != 1 || h[0].User != "Janis" || h[0].OS != "windows" {
		t.Fatalf("windows homes %+v", h)
	}
	newHome := t.TempDir()
	write(t, filepath.Join(newHome, "Documents/notes.txt"), "new notes")
	dry, _ := ImportHome(homes[0].Path, newHome, nil, true, nil)
	if dry.Copied != 2 || dry.Present != 1 {
		t.Fatalf("dry %+v", dry)
	}
	if _, err := os.Stat(filepath.Join(newHome, "Documents/thesis.txt")); err == nil {
		t.Fatal("dry run copied")
	}
	res, err := ImportHome(homes[0].Path, newHome, nil, false, nil)
	if err != nil || res.Copied != 2 || res.Kept != 1 || res.Skipped != 5000 {
		t.Fatalf("%+v %v", res, err)
	}
	if b, _ := os.ReadFile(filepath.Join(newHome, "Documents/notes.txt")); string(b) != "new notes" {
		t.Fatal("overwrote a newer file")
	}
	only, _ := ImportHome(homes[0].Path, t.TempDir(), []string{".config"}, false, nil)
	if only.Copied != 1 {
		t.Fatalf("only %+v", only)
	}
}

func TestUnpackImage(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write([]byte("raw disk bytes"))
	gz.Close()
	src := filepath.Join(dir, "disk.img.gz")
	os.WriteFile(src, buf.Bytes(), 0o644)
	out, err := Unpack(src, t.TempDir())
	if err != nil || filepath.Base(out) != "disk.img" {
		t.Fatalf("%s %v", out, err)
	}
	if b, _ := os.ReadFile(out); string(b) != "raw disk bytes" {
		t.Fatal("content")
	}
	if _, err := MountImage(src); err == nil || !strings.Contains(err.Error(), "unpack") {
		t.Fatalf("compressed image: %v", err)
	}
	cz := t.TempDir()
	write(t, filepath.Join(cz, "disk"), "sda")
	write(t, filepath.Join(cz, "parts"), "sda1")
	write(t, filepath.Join(cz, "sda1.ext4-ptcl-img.gz.aa"), "x")
	if _, err := MountImage(cz); err == nil || !strings.Contains(err.Error(), "Clonezilla") {
		t.Fatalf("clonezilla: %v", err)
	}
}
