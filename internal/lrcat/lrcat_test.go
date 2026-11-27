package lrcat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

func TestBigCatalog(t *testing.T) {
	fs, err := Folders("testdata/big.lrcat")
	if err != nil {
		t.Fatal(err)
	}
	// 3000 folders + the root folder itself + one with a long name
	if len(fs) != 3002 {
		t.Fatalf("%d folders", len(fs))
	}
	have := map[string]bool{}
	long := false
	for _, f := range fs {
		have[f.Path] = true
		long = long || strings.Count(f.Path, "Very long name") == 120
	}
	for _, want := range []string{"/Volumes/Weddings SSD/Clients", "/Volumes/Weddings SSD/Clients/Smith 0001", "C:/Users/Anna/Pictures/Smith 2998"} {
		if !have[want] {
			t.Errorf("missing %q", want)
		}
	}
	if !long {
		t.Error("a path stored on overflow pages was not read")
	}
}

func TestRecentChangesInWAL(t *testing.T) {
	fs, err := Folders("testdata/wal.lrcat")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range fs {
		got[f.Path] = true
	}
	if !got["/home/anna/Photos/2023"] || !got["/home/anna/Photos/2024/new shoot"] {
		t.Fatalf("%v", fs)
	}
}

func TestNotACatalog(t *testing.T) {
	if _, err := Folders("lrcat.go"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestAwareness(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	b, _ := os.ReadFile("testdata/big.lrcat")
	os.MkdirAll(filepath.Join(root, "Lightroom"), 0o755)
	os.WriteFile(filepath.Join(root, "Lightroom", "Main.lrcat"), b, 0o644)
	_ = st.PutDrive(catalog.Drive{ID: "w", Label: "Weddings SSD", VolumeName: "Weddings SSD"})
	_ = st.SaveEntries("w", []catalog.Entry{{Path: "Lightroom/Main.lrcat", Size: int64(len(b))}, {Path: "Clients/Smith 0001/a.CR2", Size: 1}})
	ks, err := Refresh(st, ops.Roots{"w": root})
	if err != nil || len(ks) != 1 {
		t.Fatalf("%+v %v", ks, err)
	}
	// The Mac paths /Volumes/Weddings SSD/Clients/... map onto the drive; C:/... are unknown.
	if len(ks[0].Folders) != 1502 || len(ks[0].Unmapped) != 1500 {
		t.Fatalf("mapped %d, unmapped %d", len(ks[0].Folders), len(ks[0].Unmapped))
	}
	p := ops.Plan{Steps: []ops.Step{
		{Op: ops.OpMove, Drive: "w", From: "Clients/Smith 0001/a.CR2", To: "Elsewhere/a.CR2"},
		{Op: ops.OpMove, Drive: "w", From: "Other/x.jpg", To: "Other/y.jpg"},
		{Op: ops.OpCopy, Drive: "w", From: "Clients/Smith 0001/a.CR2", To: "Backup/a.CR2"},
		{Op: ops.OpMove, Drive: "w", From: "Clients", To: "Customers"},
	}}
	cs := Conflicts(st, p)
	if len(cs) != 2 || cs[0].Step != 1 || cs[1].Step != 4 {
		t.Fatalf("%+v", cs)
	}
	if !strings.Contains(Describe(cs), "Lightroom") {
		t.Fatal("no explanation")
	}
	// Remembered while the drive is unplugged.
	if ks, _ := Refresh(st, ops.Roots{}); len(ks) != 1 || len(ks[0].Folders) != 1502 {
		t.Fatal("forgotten while unplugged")
	}
}
