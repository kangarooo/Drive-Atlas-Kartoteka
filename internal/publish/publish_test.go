package publish

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// exifBlock builds "Exif\0\0" + a little-endian TIFF with IFD0
// {Orientation=6, Model="TestCam R5", GPS→{lat 56°57'}} and IFD1 with a
// thumbnail.
func exifBlock() []byte {
	le := binary.LittleEndian
	t := make([]byte, 400)
	copy(t, "II*\x00")
	le.PutUint32(t[4:], 8)
	// IFD0 at 8: 3 entries
	le.PutUint16(t[8:], 3)
	entry := func(at int, tag, typ uint16, n, val uint32) {
		le.PutUint16(t[at:], tag)
		le.PutUint16(t[at+2:], typ)
		le.PutUint32(t[at+4:], n)
		le.PutUint32(t[at+8:], val)
	}
	entry(10, 0x0110, 2, 11, 200) // Model -> 200
	entry(22, 0x0112, 3, 1, 6)    // Orientation 6
	entry(34, 0x8825, 4, 1, 100)  // GPS IFD at 100
	le.PutUint32(t[46:], 300)     // IFD1 at 300
	copy(t[200:], "TestCam R5\x00")
	// GPS IFD at 100: GPSLatitude RATIONAL x3 at 150
	le.PutUint16(t[100:], 1)
	le.PutUint16(t[102:], 2)
	le.PutUint16(t[104:], 5)
	le.PutUint32(t[106:], 3)
	le.PutUint32(t[110:], 150)
	for i, v := range []uint32{56, 1, 57, 1, 1234, 100} {
		le.PutUint32(t[150+4*i:], v)
	}
	// IFD1 at 300: thumbnail offset/length
	le.PutUint16(t[300:], 2)
	le.PutUint16(t[302:], 0x0201)
	le.PutUint16(t[304:], 4)
	le.PutUint32(t[306:], 1)
	le.PutUint32(t[310:], 340)
	le.PutUint16(t[314:], 0x0202)
	le.PutUint16(t[316:], 4)
	le.PutUint32(t[318:], 1)
	le.PutUint32(t[322:], 20)
	copy(t[340:], "SECRET-THUMBNAIL-XYZ")
	return append([]byte("Exif\x00\x00"), t...)
}

func photo(t *testing.T, p string, w, h int, addExif bool) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	data := buf.Bytes()
	if addExif {
		data = withExif(data, exifBlock())
	}
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, data, 0o644)
}

func setup(t *testing.T, files map[string][2]int) (*catalog.Store, string) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	var es []catalog.Entry
	for p, wh := range files {
		photo(t, filepath.Join(root, filepath.FromSlash(p)), wh[0], wh[1], strings.Contains(p, "gps"))
		es = append(es, catalog.Entry{Path: p, Size: 1})
	}
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", es)
	return st, root
}

func TestExportCleansMetadata(t *testing.T) {
	st, root := setup(t, map[string][2]int{"Shoot/gps.jpg": {300, 200}})
	out := filepath.Join(t.TempDir(), "web")
	web, _ := FindPreset("web")
	res, err := Export(st, "d", root, "Shoot", out, Options{Preset: web})
	if err != nil || res.Done != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	b, _ := os.ReadFile(filepath.Join(out, "gps.jpg"))
	if !bytes.Contains(b, []byte("TestCam R5")) {
		t.Fatal("camera model should be kept")
	}
	if bytes.Contains(b, []byte("SECRET-THUMBNAIL")) {
		t.Fatal("old thumbnail leaked into the copy")
	}
	lat := make([]byte, 8)
	binary.LittleEndian.PutUint32(lat, 56)
	binary.LittleEndian.PutUint32(lat[4:], 1)
	if bytes.Contains(b, append(lat, 57, 0, 0, 0)) {
		t.Fatal("GPS latitude still in the copy")
	}
	m, err := media.ReadMeta(filepath.Join(out, "gps.jpg"))
	if err != nil || m.Orientation > 1 {
		t.Fatalf("orientation must be reset: %+v %v", m, err)
	}
	// Orientation 6 = turned 90°: the copy is upright, so portrait.
	img, _ := jpeg.Decode(bytes.NewReader(b))
	if img.Bounds().Dx() != 200 || img.Bounds().Dy() != 300 {
		t.Fatalf("not turned upright: %v", img.Bounds())
	}
	// The original is untouched.
	orig, _ := os.ReadFile(filepath.Join(root, "Shoot/gps.jpg"))
	if !bytes.Contains(orig, []byte("SECRET-THUMBNAIL")) {
		t.Fatal("the original was changed")
	}
	// Keeping GPS on request.
	out2 := filepath.Join(t.TempDir(), "keep")
	Export(st, "d", root, "Shoot", out2, Options{Preset: web, KeepGPS: true})
	b2, _ := os.ReadFile(filepath.Join(out2, "gps.jpg"))
	if !bytes.Contains(b2, append(lat, 57, 0, 0, 0)) {
		t.Fatal("--keep-gps lost the location")
	}
}

func TestPresetsCropAndWatermark(t *testing.T) {
	st, root := setup(t, map[string][2]int{"A/wide.jpg": {1500, 1000}, "A/B/deep.jpg": {400, 400}})
	logo := image.NewNRGBA(image.Rect(0, 0, 40, 20))
	for i := range logo.Pix {
		logo.Pix[i] = 255 // white, opaque
	}
	lp := filepath.Join(t.TempDir(), "logo.png")
	f, _ := os.Create(lp)
	png.Encode(f, logo)
	f.Close()
	ig, _ := FindPreset("instagram")
	out := filepath.Join(t.TempDir(), "ig")
	res, err := Export(st, "d", root, "A", out, Options{Preset: ig, Recursive: true, StripAll: true,
		Watermark: &Watermark{File: lp, Position: "br", Size: 25, Opacity: 100}})
	if err != nil || res.Done != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	b, _ := os.ReadFile(filepath.Join(out, "wide.jpg"))
	img, _ := jpeg.Decode(bytes.NewReader(b))
	if img.Bounds().Dx()*5 != img.Bounds().Dy()*4 {
		t.Fatalf("not 4:5: %v", img.Bounds())
	}
	r, g, bb, _ := img.At(img.Bounds().Dx()-30, img.Bounds().Dy()-20).RGBA()
	if r>>8 < 230 || g>>8 < 230 || bb>>8 < 230 {
		t.Fatal("watermark not in the bottom-right corner")
	}
	if _, err := os.Stat(filepath.Join(out, "B", "deep.jpg")); err != nil {
		t.Fatal("sub-folders not kept")
	}
	if _, err := Export(st, "d", root, "A", out, Options{Preset: ig}); err == nil {
		t.Fatal("exporting into a non-empty folder must be refused")
	}
}

type fakeWP struct {
	mu     sync.Mutex
	media  []string
	posts  []map[string]any
	cats   []string
	authOK bool
}

func (f *fakeWP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("anna:abcdefgh"))
	if r.Header.Get("Authorization") != want {
		w.WriteHeader(401)
		w.Write([]byte(`{"message":"Sorry, you are not allowed"}`))
		return
	}
	f.authOK = true
	switch {
	case r.URL.Path == "/wp-json/wp/v2/users/me":
		w.Write([]byte(`{"name":"Anna"}`))
	case r.URL.Path == "/wp-json/wp/v2/media" && r.Method == "POST":
		io.Copy(io.Discard, r.Body)
		f.media = append(f.media, r.Header.Get("Content-Disposition"))
		json.NewEncoder(w).Encode(map[string]any{"id": len(f.media), "source_url": "https://x/" + r.Header.Get("Content-Type")})
	case r.URL.Path == "/wp-json/wp/v2/categories" && r.Method == "GET":
		w.Write([]byte(`[]`))
	case r.URL.Path == "/wp-json/wp/v2/categories":
		var c map[string]string
		json.NewDecoder(r.Body).Decode(&c)
		f.cats = append(f.cats, c["name"])
		json.NewEncoder(w).Encode(map[string]any{"id": 70 + len(f.cats)})
	case r.URL.Path == "/wp-json/wp/v2/posts":
		var p map[string]any
		json.NewDecoder(r.Body).Decode(&p)
		f.posts = append(f.posts, p)
		json.NewEncoder(w).Encode(map[string]any{"id": 500 + len(f.posts), "link": "https://x/?p=1"})
	default:
		w.WriteHeader(404)
	}
}

func TestWordPressGalleries(t *testing.T) {
	st, root := setup(t, map[string][2]int{"Weddings/Smith/a.jpg": {50, 40}, "Weddings/Smith/b.jpg": {50, 40}, "Weddings/Jones/c.jpg": {50, 40}})
	full, _ := FindPreset("full")
	res, err := Export(st, "d", root, "", filepath.Join(t.TempDir(), "out"), Options{Preset: full, Recursive: true})
	if err != nil || res.Done != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	fake := &fakeWP{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	wp := &WordPress{Site: srv.URL, User: "anna", Password: "abcd efgh"}
	if _, err := (&WordPress{Site: "http://example.com", User: "a", Password: "b"}).Check(); err == nil {
		t.Fatal("plain http to a remote site must be refused")
	}
	wp.Site = strings.Replace(srv.URL, "127.0.0.1", "127.0.0.1", 1)
	if name, err := wp.Check(); err != nil || name != "Anna" {
		t.Fatalf("check: %q %v", name, err)
	}
	gs, err := wp.Upload(res, UploadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(gs) != 2 || len(fake.posts) != 2 || len(fake.media) != 3 {
		t.Fatalf("galleries %+v posts %d media %d", gs, len(fake.posts), len(fake.media))
	}
	for _, p := range fake.posts {
		if p["status"] != "draft" {
			t.Fatal("posts must be drafts by default")
		}
		if !strings.Contains(p["content"].(string), "wp:gallery") {
			t.Fatal("no gallery block")
		}
	}
	if len(fake.cats) != 1 || fake.cats[0] != "Weddings" {
		t.Fatalf("category from the parent folder: %v", fake.cats)
	}
	bad := &WordPress{Site: srv.URL, User: "anna", Password: "wrong"}
	if _, err := bad.Check(); err == nil || !strings.Contains(err.Error(), "application password") {
		t.Fatalf("bad password: %v", err)
	}
}

func TestRcloneMissing(t *testing.T) {
	if _, ok := RcloneAvailable(); ok {
		t.Skip("rclone installed")
	}
	if err := Rclone(t.TempDir(), "b2:x", io.Discard); err == nil || !strings.Contains(err.Error(), "rclone.org") {
		t.Fatalf("%v", err)
	}
}
