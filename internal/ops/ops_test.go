package ops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func setup(t *testing.T) (*catalog.Store, Roots) {
	t.Helper()
	st, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, b := t.TempDir(), t.TempDir()
	write(t, filepath.Join(a, "Shoot/Shoot/IMG_1.JPG"), "one")
	write(t, filepath.Join(a, "Shoot/Shoot/IMG_2.JPG"), "two")
	write(t, filepath.Join(a, "report.txt"), "v1")
	write(t, filepath.Join(a, "taken.txt"), "keep me")
	for _, id := range []string{"A", "B"} {
		_ = st.PutDrive(catalog.Drive{ID: id, Label: "Drive " + id})
	}
	_ = st.SaveEntries("A", []catalog.Entry{
		{Path: "Shoot", IsDir: true}, {Path: "Shoot/Shoot", IsDir: true},
		{Path: "Shoot/Shoot/IMG_1.JPG", Size: 3}, {Path: "Shoot/Shoot/IMG_2.JPG", Size: 3},
		{Path: "report.txt", Size: 2}, {Path: "taken.txt", Size: 7},
	})
	return st, Roots{"A": a, "B": b}
}

func TestApplyAndUndo(t *testing.T) {
	st, roots := setup(t)
	a, b := roots["A"], roots["B"]
	p := &Plan{Kind: "flatten", Title: "test", Steps: []Step{
		{Op: OpMove, Drive: "A", From: "Shoot/Shoot/IMG_1.JPG", To: "Shoot/IMG_1.JPG"},
		{Op: OpMove, Drive: "A", From: "Shoot/Shoot/IMG_2.JPG", To: "Shoot/IMG_2.JPG"},
		{Op: OpRmdir, Drive: "A", From: "Shoot/Shoot"},
		{Op: OpMove, Drive: "A", From: "report.txt", To: "Docs/2024/report.txt"},
		{Op: OpCopy, Drive: "A", From: "taken.txt", ToDrive: "B", To: "Backup/taken.txt"},
	}}
	if err := Save(st, p); err != nil {
		t.Fatal(err)
	}
	// Dry run changes nothing.
	if r, err := Apply(st, p, roots, true); err != nil || r.Done != 5 || r.Failed != 0 {
		t.Fatalf("dry run: %+v %v", r, err)
	}
	if !exists(filepath.Join(a, "Shoot/Shoot/IMG_1.JPG")) {
		t.Fatal("dry run moved a file")
	}
	r, err := Apply(st, p, roots, false)
	if err != nil || r.Done != 5 {
		t.Fatalf("apply: %+v %v", r, err)
	}
	if read(t, filepath.Join(a, "Shoot/IMG_1.JPG")) != "one" || exists(filepath.Join(a, "Shoot/Shoot")) {
		t.Fatal("flatten did not happen")
	}
	if read(t, filepath.Join(b, "Backup/taken.txt")) != "keep me" || read(t, filepath.Join(a, "taken.txt")) != "keep me" {
		t.Fatal("copy wrong")
	}
	es, _ := st.Entries("A")
	paths := map[string]bool{}
	for _, e := range es {
		paths[e.Path] = true
	}
	if !paths["Shoot/IMG_1.JPG"] || paths["Shoot/Shoot"] || !paths["Docs/2024/report.txt"] || !paths["Docs"] {
		t.Fatalf("catalog not updated: %v", paths)
	}
	if bs, _ := st.Entries("B"); len(bs) == 0 {
		t.Fatal("copy not in catalog of B")
	}
	loaded, _ := Load(st, p.ID[:4])
	if loaded.State() != "done" {
		t.Fatalf("state = %s", loaded.State())
	}
	if err := Remove(st, p.ID); err == nil {
		t.Fatal("removing an applied plan must be refused")
	}

	r, err = Undo(st, &loaded, roots)
	if err != nil || r.Done != 5 {
		t.Fatalf("undo: %+v %v", r, err)
	}
	if read(t, filepath.Join(a, "Shoot/Shoot/IMG_1.JPG")) != "one" || read(t, filepath.Join(a, "report.txt")) != "v1" {
		t.Fatal("undo did not restore files")
	}
	if exists(filepath.Join(a, "Docs")) || exists(filepath.Join(b, "Backup")) {
		t.Fatal("undo left folders it made")
	}
	if !exists(filepath.Join(a, "taken.txt")) {
		t.Fatal("undo removed the original of a copy")
	}
	if loaded.State() != "undone" {
		t.Fatalf("state = %s", loaded.State())
	}
}

func TestNeverOverwrites(t *testing.T) {
	st, roots := setup(t)
	p := &Plan{Steps: []Step{{Op: OpMove, Drive: "A", From: "report.txt", To: "taken.txt"}}}
	r, _ := Apply(st, p, roots, false)
	if r.Failed != 1 || read(t, filepath.Join(roots["A"], "taken.txt")) != "keep me" {
		t.Fatalf("overwrote a file: %+v", r)
	}
}

func TestWaitsForUnpluggedDrive(t *testing.T) {
	st, roots := setup(t)
	delete(roots, "B")
	p := &Plan{Steps: []Step{
		{Op: OpCopy, Drive: "A", From: "taken.txt", ToDrive: "B", To: "taken.txt"},
		{Op: OpMove, Drive: "A", From: "report.txt", To: "report-v1.txt"},
	}}
	r, _ := Apply(st, p, roots, false)
	if r.Waiting != 1 || r.Done != 1 || p.Steps[0].Status != Waiting {
		t.Fatalf("%+v %+v", r, p.Steps)
	}
}

func TestRmdirOnlyEmpty(t *testing.T) {
	st, roots := setup(t)
	p := &Plan{Steps: []Step{{Op: OpRmdir, Drive: "A", From: "Shoot"}}}
	r, _ := Apply(st, p, roots, false)
	if r.Failed != 1 || !exists(filepath.Join(roots["A"], "Shoot/Shoot/IMG_1.JPG")) {
		t.Fatalf("removed a full folder: %+v", r)
	}
}

func TestBadPaths(t *testing.T) {
	st, roots := setup(t)
	p := &Plan{Steps: []Step{{Op: OpMove, Drive: "A", From: "report.txt", To: "../escape.txt"}}}
	r, _ := Apply(st, p, roots, false)
	if r.Failed != 1 || exists(filepath.Join(filepath.Dir(roots["A"]), "escape.txt")) {
		t.Fatalf("path escaped the drive: %+v", r)
	}
}
