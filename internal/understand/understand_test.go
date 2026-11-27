package understand

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
)

func fill(w, h int, f func(x, y int) color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, f(x, y))
		}
	}
	return img
}

func TestColourTags(t *testing.T) {
	cases := map[string]*image.RGBA{
		"sunset": fill(200, 150, func(x, y int) color.RGBA {
			if y < 90 {
				return color.RGBA{240, uint8(90 + y/2), 40, 255}
			}
			return color.RGBA{30, 20, 30, 255}
		}),
		"night": fill(200, 150, func(x, y int) color.RGBA {
			if (x/6)%5 == 0 && (y/6)%4 == 0 { // lamps: small bright blobs
				return color.RGBA{255, 240, 200, 255}
			}
			return color.RGBA{8, 10, 25, 255}
		}),
		"greenery":        fill(200, 150, func(x, y int) color.RGBA { return color.RGBA{40, uint8(120 + x%60), 50, 255} }),
		"black-and-white": fill(200, 150, func(x, y int) color.RGBA { v := uint8(x); return color.RGBA{v, v, v, 255} }),
		"sky": fill(200, 150, func(x, y int) color.RGBA {
			n := uint8((x*13 + y*7) % 40) // a photo, not a flat graphic
			if y < 70 {
				return color.RGBA{60 + uint8(x/3), 120 + uint8(y), 200 + n/2, 255}
			}
			return color.RGBA{110 + n, 90 + n, 70 + n, 255}
		}),
		"graphic": fill(200, 150, func(x, y int) color.RGBA {
			if x > 60 && x < 140 && y > 40 && y < 110 {
				return color.RGBA{40, 110, 220, 255}
			}
			return color.RGBA{255, 255, 255, 255}
		}),
	}
	for want, img := range cases {
		got := media.ColourTags(img)
		if !strings.Contains(" "+strings.Join(got, " ")+" ", " "+want+" ") {
			t.Errorf("%s: got %v", want, got)
		}
	}
	if got := media.ColourTags(fill(300, 200, func(x, y int) color.RGBA { return color.RGBA{236, 240, uint8(246 - y/40), 255} })); strings.Contains(strings.Join(got, " "), "snow") {
		t.Errorf("a flat pale background is not snow: %v", got)
	}
	if got := media.ColourTags(fill(100, 100, func(x, y int) color.RGBA { return color.RGBA{150, 120, 110, 255} })); strings.Join(got, " ") != "graphic" {
		t.Errorf("a plain one-colour picture got %v", got)
	}
}

func TestSearchByTagsInLatvian(t *testing.T) {
	q, _ := query.Parse("suns")
	e := catalog.Entry{Path: "2024/IMG_1.JPG", Tags: "dog grass"}
	if !q.MatchEntry(e) {
		t.Fatal("Latvian 'suns' should find a photo tagged dog")
	}
	q, _ = query.Parse("sunset")
	if q.MatchEntry(e) {
		t.Fatal("wrong tag matched")
	}
	q, _ = query.Parse("tag:gras")
	if !q.MatchEntry(e) {
		t.Fatal("prefix of a tag should match")
	}
	q, _ = query.Parse("-suns")
	if q.MatchEntry(e) {
		t.Fatal("excluding a tag word")
	}
}

func TestRunWithModelAndOfflinePreviews(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Archive"})
	// A saved preview only: the drive is unplugged.
	img := fill(160, 120, func(x, y int) color.RGBA {
		if y < 70 {
			return color.RGBA{240, uint8(90 + y/2), 40, 255}
		}
		return color.RGBA{20, 20, 30, 255}
	})
	os.MkdirAll(filepath.Dir(st.ThumbPath("d", "x")), 0o755)
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, nil)
	os.WriteFile(st.ThumbPath("d", "Trip/IMG_9.JPG"), buf.Bytes(), 0o644)
	_ = st.SaveEntries("d", []catalog.Entry{{Path: "Trip/IMG_9.JPG", Size: 100, Thumb: true}, {Path: "Trip/IMG_10.JPG", Size: 100}})

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			w.Write([]byte(`{"models":[{"name":"llama3:latest"},{"name":"moondream:latest"}]}`))
		case "/api/generate":
			calls++
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if req["model"] != "moondream:latest" || len(req["images"].([]any)) != 1 {
				t.Errorf("request %v", req)
			}
			w.Write([]byte(`{"response":"Dog, beach, sunset, \"a person\", The Sea.\n"}`))
		}
	}))
	defer srv.Close()
	res, err := Run(st, Options{Model: &Ollama{URL: srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "moondream:latest" || res.Described != 1 || res.Skipped != 1 || calls != 1 {
		t.Fatalf("%+v calls=%d", res, calls)
	}
	es, _ := st.Entries("d")
	var tags string
	for _, e := range es {
		if e.Path == "Trip/IMG_9.JPG" {
			tags = e.Tags
		}
	}
	for _, w := range []string{"dog", "beach", "sunset", "person", "sea"} {
		if !strings.Contains(" "+tags+" ", " "+w+" ") {
			t.Errorf("missing %q in %q", w, tags)
		}
	}
	// Second run: already described, the model isn't asked again.
	if res2, _ := Run(st, Options{Model: &Ollama{URL: srv.URL}}); res2.Described != 0 || calls != 1 {
		t.Fatalf("described again: %+v", res2)
	}
	ws := Words(st)
	if len(ws) == 0 || ws[0].Count != 1 {
		t.Fatalf("words %+v", ws)
	}
	for _, w := range ws {
		if w.Word == modelMark {
			t.Fatal("internal mark listed as a word")
		}
	}
}

func TestNoOllama(t *testing.T) {
	o := &Ollama{URL: "http://127.0.0.1:1"}
	if _, err := o.Available(); err == nil || !strings.Contains(err.Error(), "ollama") {
		t.Fatalf("%v", err)
	}
}

func TestDesktopIndex(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Weddings SSD", Location: "shelf B"})
	_ = st.SaveEntries("d", []catalog.Entry{{Path: "Clients/Smith", IsDir: true}, {Path: "Clients/Smith/IMG_0423.CR2", Size: 9, Tags: "bride cake ~ai"}})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mine.html"), []byte("<p>not ours</p>"), 0o644)
	os.WriteFile(filepath.Join(dir, "old.html"), []byte(marker), 0o644)
	res, err := WriteDesktopIndex(st, dir)
	if err != nil || res.Pages != 1 || res.Removed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "Weddings SSD – Clients › Smith.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"IMG_0423.CR2", "shelf B", "bride cake"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(string(b), "~ai") {
		t.Error("internal mark on the page")
	}
	if _, err := os.Stat(filepath.Join(dir, "mine.html")); err != nil {
		t.Fatal("a file that isn't ours was removed")
	}
}
