package cull

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/xmp"
)

func ip(i int) *int       { return &i }
func sp(s string) *string { return &s }

func setup(t *testing.T) (*catalog.Store, string) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	for _, f := range []string{"S/IMG_1.CR2", "S/IMG_1.JPG", "S/IMG_2.JPG"} {
		os.MkdirAll(filepath.Join(root, "S"), 0o755)
		os.WriteFile(filepath.Join(root, filepath.FromSlash(f)), []byte(f), 0o644)
	}
	os.WriteFile(filepath.Join(root, "S/IMG_2.xmp"), []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description rdf:about="" xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmlns:crs="c" crs:Exposure2012="+1.0" xmp:Rating="3"/></rdf:RDF></x:xmpmeta>`), 0o644)
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", []catalog.Entry{{Path: "S/IMG_1.CR2", Size: 1}, {Path: "S/IMG_1.JPG", Size: 1}, {Path: "S/IMG_2.JPG", Size: 1}, {Path: "S/IMG_2.xmp", Size: 1}})
	return st, root
}

func entry(st *catalog.Store, p string) catalog.Entry {
	es, _ := st.Entries("d")
	for _, e := range es {
		if e.Path == p {
			return e
		}
	}
	return catalog.Entry{}
}

func TestRateOnlineAndUndo(t *testing.T) {
	st, root := setup(t)
	res, err := Set(st, "d", "S/IMG_1.CR2", root, "s1", Change{Rating: ip(5), Label: sp("green")})
	if err != nil || !res.Written || res.Label != "Green" {
		t.Fatalf("%+v %v", res, err)
	}
	m, _ := xmp.Read(filepath.Join(root, "S/IMG_1.CR2"))
	if m.Rating != 5 || m.Label != "Green" {
		t.Fatalf("sidecar %+v", m)
	}
	if e := entry(st, "S/IMG_1.JPG"); e.Rating != 5 {
		t.Fatal("the JPEG of the pair should follow")
	}
	// Existing sidecar keeps the other program's edits.
	if _, err := Set(st, "d", "S/IMG_2.JPG", root, "s1", Change{Rating: ip(-1)}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "S/IMG_2.xmp"))
	if m := xmp.Parse(string(b)); m.Rating != -1 || !contains(string(b), `crs:Exposure2012="+1.0"`) {
		t.Fatalf("%s", b)
	}
	q, _ := query.Parse("rating>=4")
	if !q.MatchEntry(entry(st, "S/IMG_1.CR2")) || q.MatchEntry(entry(st, "S/IMG_2.JPG")) {
		t.Fatal("rating search")
	}
	q, _ = query.Parse("rejected")
	if !q.MatchEntry(entry(st, "S/IMG_2.JPG")) {
		t.Fatal("rejected search")
	}
	q, _ = query.Parse("starship")
	if len(q.Terms) != 1 {
		t.Fatal("a word starting with 'stars' is a word")
	}
	r, err := Undo(st, "s1", map[string]string{"d": root})
	if err != nil || r.Undone != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(root, "S/IMG_1.xmp")); err == nil {
		t.Fatal("a sidecar we created should be removed on undo")
	}
	if m := xmp.Parse(readFile(t, filepath.Join(root, "S/IMG_2.xmp"))); m.Rating != 3 {
		t.Fatal("old sidecar content not restored")
	}
	if e := entry(st, "S/IMG_1.JPG"); e.Rating != 0 {
		t.Fatal("catalog not restored")
	}
}

func TestRateOfflineThenSync(t *testing.T) {
	st, root := setup(t)
	res, err := Set(st, "d", "S/IMG_1.JPG", "", "s2", Change{Rating: ip(4)})
	if err != nil || !res.Pending {
		t.Fatalf("%+v %v", res, err)
	}
	if r, _ := Sync(st, map[string]string{}); r.Waiting != 2 {
		t.Fatalf("%+v", r)
	}
	r, err := Sync(st, map[string]string{"d": root})
	if err != nil || r.Written != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	if m, _ := xmp.Read(filepath.Join(root, "S/IMG_1.JPG")); m.Rating != 4 {
		t.Fatal("pending rating not written")
	}
	if entry(st, "S/IMG_1.JPG").XMPPending {
		t.Fatal("still pending")
	}
}

func TestReadSidecarsWhileScanning(t *testing.T) {
	_, root := setup(t)
	es := []catalog.Entry{{Path: "S/IMG_2.JPG"}, {Path: "S/IMG_2.xmp"}, {Path: "S/IMG_1.JPG", Rating: 2, XMPPending: true}}
	ReadSidecars(root, es)
	if es[0].Rating != 3 || es[2].Rating != 2 {
		t.Fatalf("%+v", es)
	}
}

func readFile(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
