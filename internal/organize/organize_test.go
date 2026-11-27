package organize

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
)

var day = time.Date(2024, 6, 14, 15, 30, 0, 0, time.Local)

func TestRender(t *testing.T) {
	c := Context{Name: "IMG_0001", Ext: "jpg", Folder: "Smith", Time: day, Seq: 7, Vars: map[string]string{"client": "Smith/Jones"}}
	cases := map[string]string{
		"{date:YYYYMMDD}_{client}_{seq:4}": "20240614_Smith-Jones_0007",
		"{date}_{name}":                    "2024-06-14_IMG_0001",
		"{date:YYYY-MM-DD hh.mm}":          "2024-06-14 15.30",
		"{camera}_{name}":                  "IMG_0001",
		"{folder}-{seq:3}":                 "Smith-007",
	}
	for tmpl, want := range cases {
		if got := Render(tmpl, c, false); got != want {
			t.Errorf("Render(%q) = %q, want %q", tmpl, got, want)
		}
	}
	if got := Render("{date:YYYY}/{date:YYYY-MM-DD}_{folder}", c, true); got != "2024/2024-06-14_Smith" {
		t.Errorf("pattern = %q", got)
	}
	if err := Check("{client}_{seq}", nil); err == nil || !strings.Contains(err.Error(), "--set client=") {
		t.Errorf("missing field not reported: %v", err)
	}
}

func setup(t *testing.T, files map[string]int64) (*catalog.Store, string) {
	t.Helper()
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	var es []catalog.Entry
	for p, taken := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(p), 0o644)
		es = append(es, catalog.Entry{Path: p, Size: int64(len(p)), ModTime: taken, Taken: taken})
	}
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", es)
	return st, root
}

func TestRenameKeepsPairsAndApplies(t *testing.T) {
	t1, t2, t3 := day.Unix(), day.Add(time.Hour).Unix(), day.Add(2*time.Hour).Unix()
	st, root := setup(t, map[string]int64{
		"Smith/IMG_9.JPG": t1, "Smith/IMG_9.CR2": t1, "Smith/IMG_9.xmp": t1,
		"Smith/IMG_2.JPG": t2, "Smith/DSC_5.JPG": t3, "Smith/Other/x.jpg": t3,
	})
	p, err := RenamePlan(st, "d", "Smith", "{date:YYYYMMDD}_{client}_{seq:3}", Options{Vars: map[string]string{"client": "Smith"}})
	if err != nil {
		t.Fatal(err)
	}
	var tos []string
	for _, s := range p.Steps {
		tos = append(tos, s.To)
	}
	sort.Strings(tos)
	want := []string{"Smith/20240614_Smith_001.CR2", "Smith/20240614_Smith_001.JPG", "Smith/20240614_Smith_001.xmp",
		"Smith/20240614_Smith_002.JPG", "Smith/20240614_Smith_003.JPG"}
	if strings.Join(tos, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", tos)
	}
	if _, err := ops.Apply(st, &p, ops.Roots{"d": root}, false); err != nil {
		t.Fatal(err)
	}
	if p.State() != "done" {
		t.Fatalf("state %s: %+v", p.State(), p.Steps)
	}
	if _, err := os.Stat(filepath.Join(root, "Smith/20240614_Smith_001.CR2")); err != nil {
		t.Fatal("not renamed")
	}
}

func TestRenameAvoidsClashesAndCycles(t *testing.T) {
	// Swapping names: a.jpg (later) and b.jpg (earlier) renamed by date to
	// 1 and 2 where "2.jpg" already exists as a third file.
	st, root := setup(t, map[string]int64{"F/b.jpg": day.Unix(), "F/a.jpg": day.Add(time.Hour).Unix(), "F/2.jpg": day.Add(2 * time.Hour).Unix()})
	p, err := RenamePlan(st, "d", "F", "{seq}", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ops.Check(p); err != nil {
		t.Fatalf("plan invalid: %v %+v", err, p.Steps)
	}
	r, err := ops.Apply(st, &p, ops.Roots{"d": root}, false)
	if err != nil || r.Failed != 0 {
		t.Fatalf("%+v %v %+v", r, err, p.Steps)
	}
	got, _ := filepath.Glob(filepath.Join(root, "F", "*"))
	var names []string
	for _, g := range got {
		names = append(names, filepath.Base(g))
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "1.jpg,2.jpg,3.jpg" {
		t.Fatalf("names = %v", names)
	}
	b, _ := os.ReadFile(filepath.Join(root, "F/1.jpg"))
	if string(b) != "F/b.jpg" {
		t.Fatalf("1.jpg holds %q, want the earliest photo", b)
	}
}

func TestSortByDate(t *testing.T) {
	d1, d2 := day.Unix(), day.AddDate(0, 1, 0).Unix()
	st, root := setup(t, map[string]int64{"Dump/a.JPG": d1, "Dump/a.CR2": d1, "Dump/b.JPG": d2})
	p, err := SortPlan(st, "d", "Dump", "{date:YYYY}/{date:YYYY-MM-DD}", InFolder, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ops.Apply(st, &p, ops.Roots{"d": root}, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Dump/2024/2024-06-14/a.JPG", "Dump/2024/2024-06-14/a.CR2", "Dump/2024/2024-07-14/b.JPG"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if _, err := ops.Undo(st, &p, ops.Roots{"d": root}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Dump/2024")); err == nil {
		t.Fatal("undo left the date folders")
	}
}

func TestSortInParentRemovesEmptiedFolder(t *testing.T) {
	st, root := setup(t, map[string]int64{"Old/Smith copy/a.jpg": day.Unix(), "Old/Smith copy/b.jpg": day.Unix(), "Old/keep.txt": day.Unix()})
	os.MkdirAll(filepath.Join(root, "Old/Empty before"), 0o755)
	es, _ := st.Entries("d")
	es = append(append([]catalog.Entry(nil), es...), catalog.Entry{Path: "Old/Empty before", IsDir: true}, catalog.Entry{Path: "Old/Smith copy", IsDir: true}, catalog.Entry{Path: "Old", IsDir: true})
	_ = st.SaveEntries("d", es)
	p, err := SortPlan(st, "d", "Old/Smith copy", "{date:YYYY-MM-DD}_{folder}", InParent, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := ops.Apply(st, &p, ops.Roots{"d": root}, false); err != nil || r.Failed != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(root, "Old/2024-06-14_Smith copy/a.jpg")); err != nil {
		t.Fatal("not moved")
	}
	if _, err := os.Stat(filepath.Join(root, "Old/Smith copy")); err == nil {
		t.Fatal("emptied folder left behind")
	}
	if _, err := os.Stat(filepath.Join(root, "Old/Empty before")); err != nil {
		t.Fatal("a folder that was empty before was removed")
	}
	if _, err := ops.Undo(st, &p, ops.Roots{"d": root}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Old/Smith copy/a.jpg")); err != nil {
		t.Fatal("undo failed")
	}
}

func TestMessy(t *testing.T) {
	files := map[string]int64{"New folder (3)/x.jpg": day.Unix(), "Weddings/Smith/a.jpg": day.Unix(), "Card/DCIM/100CANON/i.jpg": day.Unix()}
	for i := 0; i < 30; i++ {
		files["Import/IMG_"+string(rune('A'+i))+".JPG"] = day.AddDate(0, 0, i%5).Unix()
	}
	st, _ := setup(t, files)
	fs, err := Messy(st, SuggestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range fs {
		got[f.Folder] = f.Reason
	}
	if _, ok := got["New folder (3)"]; !ok {
		t.Errorf("generic name not found: %v", got)
	}
	if !strings.Contains(got["Import"], "5 different days") {
		t.Errorf("card dump not found: %v", got)
	}
	if _, ok := got["Weddings/Smith"]; ok {
		t.Error("a tidy folder was flagged")
	}
	if _, ok := got["Card/DCIM/100CANON"]; ok {
		t.Error("folders on a camera card are as they should be")
	}
}

func TestRenameSwapCycle(t *testing.T) {
	st, root := setup(t, map[string]int64{"F/1.jpg": day.Add(2 * time.Hour).Unix(), "F/2.jpg": day.Add(time.Hour).Unix(), "F/3.jpg": day.Unix()})
	p, err := RenamePlan(st, "d", "F", "{seq}", Options{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := ops.Apply(st, &p, ops.Roots{"d": root}, false)
	if err != nil || r.Failed != 0 {
		t.Fatalf("%+v %v %+v", r, err, p.Steps)
	}
	for want, from := range map[string]string{"1.jpg": "F/3.jpg", "2.jpg": "F/2.jpg", "3.jpg": "F/1.jpg"} {
		b, _ := os.ReadFile(filepath.Join(root, "F", want))
		if string(b) != from {
			t.Errorf("%s holds %q, want %q", want, b, from)
		}
	}
	if _, err := ops.Undo(st, &p, ops.Roots{"d": root}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "F/1.jpg"))
	if string(b) != "F/1.jpg" {
		t.Fatalf("undo of a swap failed: 1.jpg holds %q", b)
	}
}

func TestRenameRandomPermutations(t *testing.T) {
	seed := uint32(3)
	rnd := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>16) % n }
	for it := 0; it < 200; it++ {
		n := 2 + rnd(11)
		files := map[string]int64{}
		perm := make([]int, n)
		for i := range perm {
			perm[i] = i
		}
		for i := n - 1; i > 0; i-- {
			j := rnd(i + 1)
			perm[i], perm[j] = perm[j], perm[i]
		}
		for i := 0; i < n; i++ {
			files["F/"+itoa(i+1)+".jpg"] = day.Add(time.Duration(perm[i]) * time.Minute).Unix()
		}
		st, root := setup(t, files)
		p, err := RenamePlan(st, "d", "F", "{seq}", Options{})
		if err != nil {
			t.Fatal(err)
		}
		r, err := ops.Apply(st, &p, ops.Roots{"d": root}, false)
		if err != nil || r.Failed != 0 {
			t.Fatalf("perm %v: %+v %v %+v", perm, r, err, p.Steps)
		}
		for i := 0; i < n; i++ {
			// The file that was i+1.jpg has rank perm[i], so it is now perm[i]+1.jpg.
			b, _ := os.ReadFile(filepath.Join(root, "F", itoa(perm[i]+1)+".jpg"))
			if string(b) != "F/"+itoa(i+1)+".jpg" {
				t.Fatalf("perm %v: %d.jpg holds %q", perm, perm[i]+1, b)
			}
		}
		if r, err := ops.Undo(st, &p, ops.Roots{"d": root}); err != nil || r.Failed != 0 {
			t.Fatalf("undo perm %v: %+v %v", perm, r, err)
		}
		for i := 0; i < n; i++ {
			b, _ := os.ReadFile(filepath.Join(root, "F", itoa(i+1)+".jpg"))
			if string(b) != "F/"+itoa(i+1)+".jpg" {
				t.Fatalf("undo perm %v: %d.jpg holds %q", perm, i+1, b)
			}
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
