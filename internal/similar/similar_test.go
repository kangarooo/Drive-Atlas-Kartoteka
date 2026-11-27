package similar

import (
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func scene(w, h int, seed float64) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/float64(w), float64(y)/float64(h)
			v := 128 + 100*math.Sin(fx*7*seed+fy*3)*math.Cos(fy*5-seed)
			img.Set(x, y, color.RGBA{uint8(v), uint8(255 - v), uint8(fx * 255), 255})
		}
	}
	return img
}

func save(t *testing.T, p string, img image.Image, q int) int64 {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(p) == ".png" {
		png.Encode(f, img)
	} else {
		jpeg.Encode(f, img, &jpeg.Options{Quality: q})
	}
	st, _ := f.Stat()
	f.Close()
	return st.Size()
}

func TestNearDuplicatesAndPairs(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	files := map[string]int64{}
	files["Shoot/IMG_1.JPG"] = save(t, filepath.Join(root, "Shoot/IMG_1.JPG"), scene(1200, 800, 1), 95)
	files["Web/IMG_1-small.jpg"] = save(t, filepath.Join(root, "Web/IMG_1-small.jpg"), scene(600, 400, 1), 60)
	files["Export/IMG_1.png"] = save(t, filepath.Join(root, "Export/IMG_1.png"), scene(300, 200, 1), 0)
	files["Shoot/IMG_2.JPG"] = save(t, filepath.Join(root, "Shoot/IMG_2.JPG"), scene(1200, 800, 2.3), 95)
	var es []catalog.Entry
	for p, s := range files {
		es = append(es, catalog.Entry{Path: p, Size: s})
	}
	// A RAW partner (no preview inside; only its name matters for pairing).
	es = append(es, catalog.Entry{Path: "Shoot/IMG_1.CR2", Size: 30_000_000}, catalog.Entry{Path: "Shoot/IMG_3.CR2", Size: 30_000_000})
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", es)

	gs, err := Find(st, Options{Roots: map[string]string{"d": root}})
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 1 || len(gs[0].Photos) != 3 {
		t.Fatalf("groups = %+v", gs)
	}
	for _, p := range gs[0].Photos {
		if p.Path == "Shoot/IMG_2.JPG" {
			t.Fatal("a different photo was grouped")
		}
		if p.Path == "Shoot/IMG_1.JPG" && p.Pair != "Shoot/IMG_1.CR2" {
			t.Fatalf("RAW+JPEG pair not joined: %+v", p)
		}
	}
	// Fingerprints were saved: a second search works without the drive.
	gs2, _ := Find(st, Options{})
	if len(gs2) != 1 {
		t.Fatal("fingerprints not saved")
	}

	pf, _ := Pairs(st, "")
	if len(pf) != 1 || pf[0].Pairs != 1 || len(pf[0].LoneRaw) != 1 || len(pf[0].LoneJPEG) != 1 {
		t.Fatalf("pairs = %+v", pf)
	}
}
