package scan

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/dupes"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// exifJPEG builds a JPEG with a minimal EXIF block (Model, Orientation,
// DateTimeOriginal).
func exifJPEG(t *testing.T, w, h int, c color.Color, model string, orientation uint16, taken string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var body bytes.Buffer
	if err := jpeg.Encode(&body, img, nil); err != nil {
		t.Fatal(err)
	}

	// TIFF, little endian. IFD0: Model(0x110), Orientation(0x112), ExifIFD(0x8769).
	le := binary.LittleEndian
	var tf bytes.Buffer
	tf.WriteString("II*\x00")
	binary.Write(&tf, le, uint32(8))
	modelBytes := append([]byte(model), 0)
	ifd0Count := uint16(3)
	ifd0Size := 2 + int(ifd0Count)*12 + 4
	modelOff := 8 + ifd0Size
	exifOff := modelOff + len(modelBytes)
	binary.Write(&tf, le, ifd0Count)
	// Model
	binary.Write(&tf, le, uint16(0x0110))
	binary.Write(&tf, le, uint16(2))
	binary.Write(&tf, le, uint32(len(modelBytes)))
	binary.Write(&tf, le, uint32(modelOff))
	// Orientation
	binary.Write(&tf, le, uint16(0x0112))
	binary.Write(&tf, le, uint16(3))
	binary.Write(&tf, le, uint32(1))
	binary.Write(&tf, le, orientation)
	binary.Write(&tf, le, uint16(0))
	// Exif IFD pointer
	binary.Write(&tf, le, uint16(0x8769))
	binary.Write(&tf, le, uint16(4))
	binary.Write(&tf, le, uint32(1))
	binary.Write(&tf, le, uint32(exifOff))
	binary.Write(&tf, le, uint32(0)) // no IFD1
	tf.Write(modelBytes)
	// Exif IFD with DateTimeOriginal
	dateBytes := append([]byte(taken), 0)
	binary.Write(&tf, le, uint16(1))
	binary.Write(&tf, le, uint16(0x9003))
	binary.Write(&tf, le, uint16(2))
	binary.Write(&tf, le, uint32(len(dateBytes)))
	binary.Write(&tf, le, uint32(exifOff+2+12+4))
	binary.Write(&tf, le, uint32(0))
	tf.Write(dateBytes)

	var out bytes.Buffer
	out.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	binary.Write(&out, binary.BigEndian, uint16(2+6+tf.Len()))
	out.WriteString("Exif\x00\x00")
	out.Write(tf.Bytes())
	out.Write(body.Bytes()[2:]) // skip the encoder's SOI
	return out.Bytes()
}

func write(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadMeta(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jpg")
	write(t, p, exifJPEG(t, 64, 32, color.RGBA{200, 0, 0, 255}, "Canon EOS R5", 6, "2024:06:14 15:30:00"))
	m, err := media.ReadMeta(p)
	if err != nil {
		t.Fatal(err)
	}
	if m.Model != "Canon EOS R5" || m.Orientation != 6 {
		t.Fatalf("meta = %+v", m)
	}
	want := time.Date(2024, 6, 14, 15, 30, 0, 0, time.Local)
	if !m.Taken.Equal(want) {
		t.Fatalf("taken = %v, want %v", m.Taken, want)
	}
	// Orientation 6 = rotate 90°: the 64x32 picture becomes a portrait thumbnail.
	data, _, err := media.Thumbnail(p, "jpg", 32)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 16 || cfg.Height != 32 {
		t.Fatalf("thumb %dx%d, want 16x32", cfg.Width, cfg.Height)
	}
}

func TestScanAndDupes(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	red := exifJPEG(t, 300, 200, color.RGBA{220, 20, 20, 255}, "NIKON Z 6", 1, "2023:02:01 10:00:00")
	blue := exifJPEG(t, 300, 200, color.RGBA{20, 20, 220, 255}, "NIKON Z 6", 1, "2023:02:01 10:00:05")
	write(t, filepath.Join(root, "Shoot/A.jpg"), red)
	write(t, filepath.Join(root, "Shoot/B.jpg"), blue)
	write(t, filepath.Join(root, "Shoot/C.jpg"), red)
	write(t, filepath.Join(root, "Backup copy/A.jpg"), red)
	write(t, filepath.Join(root, "notes.txt"), []byte("hello"))
	write(t, filepath.Join(root, ".DS_Store"), []byte("junk"))
	write(t, filepath.Join(root, ".drive-atlas-id"), []byte(`{"id":"x"}`))

	d := catalog.Drive{ID: "d1", Label: "Test"}
	if err := store.PutDrive(d); err != nil {
		t.Fatal(err)
	}
	res, err := Drive(store, d, root, "", Options{Thumbs: ThumbsAll, ThumbSize: 64})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 5 || res.Dirs != 2 {
		t.Fatalf("files=%d dirs=%d, want 5 and 2", res.Files, res.Dirs)
	}
	if res.Thumbs != 4+2 { // 4 photos + 2 folder covers
		t.Fatalf("thumbs = %d", res.Thumbs)
	}
	es, _ := store.Entries("d1")
	var found bool
	for _, e := range es {
		if e.Path == ".DS_Store" || e.Path == ".drive-atlas-id" {
			t.Fatalf("%s should be skipped", e.Path)
		}
		if e.Path == "Shoot/B.jpg" {
			found = true
			if e.Created == 0 && (runtime.GOOS == "windows" || runtime.GOOS == "darwin") {
				t.Fatal("creation time not stored")
			}
			if e.Camera != "NIKON Z 6" || e.Taken == 0 || !e.Thumb {
				t.Fatalf("B.jpg = %+v", e)
			}
		}
	}
	if !found {
		t.Fatal("Shoot/B.jpg missing")
	}
	if !catalog.HasThumb(store.FolderCoverPath("d1", "Shoot")) {
		t.Fatal("missing folder cover")
	}
	dd, _ := store.Drive("d1")
	if dd.FileCount != 5 || dd.LastScan.IsZero() {
		t.Fatalf("drive stats not updated: %+v", dd)
	}

	// Duplicates while online.
	groups, err := dupes.Find(store, dupes.Options{Online: map[string]string{"d1": root}})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].Members) != 3 || !groups[0].Exact {
		t.Fatalf("groups = %+v", groups)
	}

	// Hashes were saved: the same answer with the drive offline.
	groups, err = dupes.Find(store, dupes.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].Members) != 3 || groups[0].Members[0].Online {
		t.Fatalf("offline groups = %+v", groups)
	}

	// Rescan keeps hashes of unchanged files.
	if _, err := Drive(store, dd, root, "", Options{Thumbs: ThumbsNone}); err != nil {
		t.Fatal(err)
	}
	es, _ = store.Entries("d1")
	for _, e := range es {
		if e.Path == "Shoot/A.jpg" && e.Hash == "" {
			t.Fatal("hash lost on rescan")
		}
	}
}
