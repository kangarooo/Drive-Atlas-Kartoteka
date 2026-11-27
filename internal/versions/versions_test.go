package versions

import (
	"strings"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func TestNormalize(t *testing.T) {
	same := []string{"report.docx", "Report final.docx", "report final (2).docx", "report_v3.docx",
		"Copy of report.docx", "report - Copy.docx", "report 2024-06-14.docx", "report_FINAL_v2.docx",
		"report__v2_2025-02-11_from-Desktop.docx", "report-labots.docx"}
	for _, n := range same {
		if got := Normalize(n); got != "report.docx" {
			t.Errorf("Normalize(%q) = %q", n, got)
		}
	}
	if Normalize("report.pdf") == Normalize("report.docx") {
		t.Error("different file types must not be one family")
	}
	if Normalize("budget 2024.xlsx") == Normalize("report.xlsx") {
		t.Error("different names grouped")
	}
}

func TestFindFamilies(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "a", Label: "Laptop"})
	_ = st.PutDrive(catalog.Drive{ID: "b", Label: "Backup"})
	_ = st.SaveEntries("a", []catalog.Entry{
		{Path: "Desktop/contract final.docx", Size: 100, ModTime: 1_700_000_000, QuickHash: "x"},
		{Path: "Work/contract final (2).docx", Size: 120, ModTime: 1_710_000_000, QuickHash: "y"},
		{Path: "Work/photo.jpg", Size: 5},
		{Path: "Work/notes.txt", Size: 5},
		{Path: "Work/notes (1).txt", Size: 6},
	})
	_ = st.SaveEntries("b", []catalog.Entry{
		{Path: "Old/contract_v1.docx", Size: 90, ModTime: 1_690_000_000},
		{Path: "Old/contract final.docx", Size: 100, ModTime: 1_700_000_000, QuickHash: "x"},
	})
	fs, err := Find(st, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("families = %+v", fs)
	}
	f := fs[0]
	if f.Versions != 3 || len(f.Members) != 4 || !f.Members[0].Main || f.Members[0].Path != "Work/contract final (2).docx" {
		t.Fatalf("family = %+v", f)
	}
	copies := 0
	for _, m := range f.Members {
		if m.Copy >= 0 {
			copies++
			if m.Suggested != "" {
				t.Error("plain copies get no new name")
			}
		} else if !m.Main && !strings.Contains(m.Suggested, "__v") {
			t.Errorf("no side name for %+v", m)
		}
	}
	if copies != 1 {
		t.Fatalf("copies = %d", copies)
	}
	p := Plan(f, Collect)
	if len(p.Steps) != 2 {
		t.Fatalf("plan = %+v", p.Steps)
	}
	for _, s := range p.Steps {
		if !strings.HasPrefix(s.To, "Work/_versions/contract final (2)__v") {
			t.Errorf("to = %s", s.To)
		}
		if s.Drive == "b" && (s.Op != "copy" || s.ToDrive != "a") {
			t.Errorf("other drive must be copied: %+v", s)
		}
	}
}
