package folderstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func TestTravelsWithTheFolder(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "Smith"), 0o755)
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", []catalog.Entry{
		{Path: "Smith/a.CR2", Size: 10, ModTime: 100, Rating: 5, Label: "Green", Tags: "bride ~ai"},
		{Path: "Smith/b.CR2", Size: 11, ModTime: 100},
		{Path: "Smith/c.CR2", Size: 12, ModTime: 100, Rating: -1},
	})
	res, err := Write(st, "d", root, "Smith", false)
	if err != nil || res.Folders != 1 || res.Files != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	// The folder was moved to another drive and renamed; a.CR2 was edited
	// by another program and c.CR2 deleted.
	moved := t.TempDir()
	os.MkdirAll(filepath.Join(moved, "2024 Smith"), 0o755)
	b, _ := os.ReadFile(filepath.Join(root, "Smith", Name))
	os.WriteFile(filepath.Join(moved, "2024 Smith", Name), b, 0o644)
	es := []catalog.Entry{
		{Path: "2024 Smith/" + Name, Size: int64(len(b))},
		{Path: "2024 Smith/a.CR2", Size: 10, ModTime: 100},
		{Path: "2024 Smith/b.CR2", Size: 11, ModTime: 100},
	}
	es[1].ModTime = 500 // edited
	cs := Import(moved, es)
	if es[1].Rating != 5 || es[1].Label != "Green" || es[1].Tags != "bride" {
		t.Fatalf("metadata didn't travel: %+v", es[1])
	}
	if len(cs) != 2 || cs[0].Path != "2024 Smith/a.CR2" || cs[1].Path != "2024 Smith/c.CR2" {
		t.Fatalf("conflicts: %+v", cs)
	}
}
