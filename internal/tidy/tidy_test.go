package tidy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

func e(p string, size int64) catalog.Entry {
	return catalog.Entry{Path: p, Size: size, ModTime: 1_700_000_000}
}
func dir(p string) catalog.Entry { return catalog.Entry{Path: p, IsDir: true} }

func TestCompareFolders(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "w", Label: "Work", Role: "working"})
	_ = st.PutDrive(catalog.Drive{ID: "b", Label: "Backup", Role: "backup"})
	_ = st.SaveEntries("w", []catalog.Entry{
		dir("Clients"), dir("Clients/Smith"), dir("Clients/Smith/RAW"),
		e("Clients/Smith/RAW/1.CR2", 5000), e("Clients/Smith/RAW/2.CR2", 5001), e("Clients/Smith/RAW/3.CR2", 5002),
		e("Clients/Smith/RAW/4.CR2", 5003),
		dir("Old"), dir("Old/Smith copy"),
		e("Old/Smith copy/1.CR2", 5000), e("Old/Smith copy/2.CR2", 5001), e("Old/Smith copy/3.CR2", 5002),
	})
	_ = st.SaveEntries("b", []catalog.Entry{
		dir("Smith"), e("Smith/RAW/1.CR2", 5000), e("Smith/RAW/2.CR2", 5001), e("Smith/RAW/3.CR2", 5002),
		e("Smith/RAW/4.CR2", 5003), e("Smith/RAW/5.CR2", 5004),
	})
	ms, err := Compare(st, CompareOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 {
		t.Fatal("no matches")
	}
	var sub *Match
	for i, m := range ms {
		t.Logf("%s %s:%s ~ %s:%s keep=%s (%s)", m.Relation, m.A.Label, m.A.Path, m.B.Label, m.B.Path, m.Keep, m.Reason)
		// "Old" holds nothing but "Smith copy", so the pair is reported one level up.
		if m.A.Path == "Old" && m.B.Path == "Clients/Smith" {
			sub = &ms[i]
		}
		if strings.HasSuffix(m.A.Path, "RAW") && strings.HasSuffix(m.B.Path, "Smith") && m.A.DriveID == m.B.DriveID {
			t.Errorf("reported a folder against its own parent: %+v", m)
		}
	}
	if sub == nil || sub.Relation != Subset || sub.Keep != "b" {
		t.Fatalf("subset not found: %+v", ms)
	}
	for _, m := range ms {
		if (m.A.DriveID == "b") != (m.B.DriveID == "b") {
			home := m.A
			if m.Keep == "b" {
				home = m.B
			}
			if home.DriveID == "b" {
				t.Errorf("a backup drive suggested as home: %+v", m)
			}
		}
	}
}

func TestMergePlanAppliesAndUndoes(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	files := map[string]string{
		"Shoot/a.jpg": strings.Repeat("a", 2000), "Shoot/b.jpg": strings.Repeat("b", 2000), "Shoot/c.jpg": strings.Repeat("c", 2000),
		"Shoot copy/a.jpg": strings.Repeat("a", 2000), "Shoot copy/b.jpg": strings.Repeat("b", 2000),
		"Shoot copy/d.jpg": strings.Repeat("d", 2000), "Shoot copy/c.jpg": strings.Repeat("C", 2001),
	}
	var es []catalog.Entry
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
		es = append(es, catalog.Entry{Path: p, Size: int64(len(body)), ModTime: 1_700_000_000})
	}
	es = append(es, dir("Shoot"), dir("Shoot copy"))
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", es)
	m := Match{A: FolderRef{DriveID: "d", Label: "Disk", Path: "Shoot"}, B: FolderRef{DriveID: "d", Label: "Disk", Path: "Shoot copy"}, Keep: "a"}
	p := MergePlan(st, m)
	if len(p.Steps) != 2 {
		t.Fatalf("steps = %+v", p.Steps)
	}
	roots := ops.Roots{"d": root}
	if _, err := ops.Apply(st, &p, roots, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Shoot/d.jpg")); err != nil {
		t.Fatal("missing file not brought over")
	}
	matches, _ := filepath.Glob(filepath.Join(root, "Shoot", "c__from-Shoot-copy_*.jpg"))
	if len(matches) != 1 {
		t.Fatal("changed version not kept beside the original")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "Shoot/c.jpg")); len(b) != 2000 {
		t.Fatal("home version was overwritten")
	}
	if _, err := ops.Undo(st, &p, roots); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Shoot copy/d.jpg")); err != nil {
		t.Fatal("undo did not bring the file back")
	}
}

func TestFlatten(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	for _, p := range []string{"Wedding/Wedding/1.jpg", "Wedding/Wedding/2.jpg", "Trip/New folder (2)/x.jpg", "Weddings/Smith/a.jpg", "Card/DCIM/100/a.jpg", "Two/Two/k.txt", "Two/other.txt"} {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte("x"), 0o644)
	}
	es := []catalog.Entry{dir("Wedding"), dir("Wedding/Wedding"), e("Wedding/Wedding/1.jpg", 1), e("Wedding/Wedding/2.jpg", 1),
		dir("Trip"), dir("Trip/New folder (2)"), e("Trip/New folder (2)/x.jpg", 1),
		dir("Weddings"), dir("Weddings/Smith"), e("Weddings/Smith/a.jpg", 1),
		dir("Card"), dir("Card/DCIM"), dir("Card/DCIM/100"), e("Card/DCIM/100/a.jpg", 1),
		dir("Two"), dir("Two/Two"), e("Two/Two/k.txt", 1), e("Two/other.txt", 1)}
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", es)
	fs, err := FindFlatten(st, FlattenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range fs {
		got[f.Folder] = f.Inner
	}
	if got["Wedding"] != "Wedding/Wedding" || got["Trip"] != "Trip/New folder (2)" || got["Two"] != "Two/Two" {
		t.Fatalf("suggestions = %v", got)
	}
	if _, ok := got["Card"]; ok {
		t.Fatal("DCIM must never be collapsed")
	}
	if _, ok := got["Weddings"]; ok {
		t.Fatal("a category folder holding one client folder must stay")
	}
	if len(fs) != 3 {
		t.Fatalf("suggestions = %v", got)
	}
	for _, f := range fs {
		if f.Folder != "Trip" {
			continue
		}
		p := FlattenPlan(st, f)
		if _, err := ops.Apply(st, &p, ops.Roots{"d": root}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, "Trip/x.jpg")); err != nil {
			t.Fatalf("not flattened: %+v", p.Counts())
		}
		if _, err := os.Stat(filepath.Join(root, "Trip/New folder (2)")); err == nil {
			t.Fatal("empty levels left behind")
		}
	}
}
