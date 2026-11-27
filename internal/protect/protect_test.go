package protect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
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
	for _, p := range u.Places {
		ssh = ssh || (p.Path == ".ssh" && p.Found)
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
	left, _ := filepath.Glob(filepath.Join(empty, "*", "*.kart-part"))
	if len(left) != 0 {
		t.Fatalf("partial files left: %v", left)
	}
}
